package endpoint

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/internal/logging"
)

type locationDNSWireQuestion struct {
	query  *dns.Packet
	wire   []byte
	source netip.AddrPort
}

func readLocationDNSIntegrationQuestion(t *testing.T, peer *net.UDPConn) locationDNSWireQuestion {
	t.Helper()
	wire, addr := readEndpointUDPTest(t, peer)
	query, err := dns.ParsePacket(wire)
	if err != nil || len(query.Questions) != 1 {
		t.Fatalf("read a DNS query: %v, %v", query, err)
	}
	return locationDNSWireQuestion{query: query, wire: wire, source: addr}
}

func answerLocationDNSIntegrationQuestion(t *testing.T, peer *net.UDPConn, question locationDNSWireQuestion, code uint16, address netip.Addr) {
	t.Helper()
	wire := append([]byte(nil), question.wire...)
	binary.BigEndian.PutUint16(wire[2:4], 0x8180|code)
	if address.IsValid() {
		wire[7] = 1
		wire = append(wire, 0xc0, 0x0c)
		wire = binary.BigEndian.AppendUint16(wire, uint16(question.query.Questions[0].Type))
		wire = binary.BigEndian.AppendUint16(wire, uint16(dns.ClassIN))
		wire = binary.BigEndian.AppendUint32(wire, 60)
		wire = binary.BigEndian.AppendUint16(wire, uint16(address.BitLen()/8))
		wire = append(wire, address.AsSlice()...)
	}
	if _, err := peer.WriteToUDPAddrPort(wire, question.source); err != nil {
		t.Fatal(err)
	}
}

func newLocationDNSIntegrationResolver(t *testing.T) (*net.UDPConn, *dns.Resolver) {
	t.Helper()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	settings := dns.DefaultSettings()
	settings.Servers = []netip.AddrPort{udpEndpointTestAddr(peer)}
	settings.RetryDelay = 2 * time.Second
	resolver, err := dns.NewResolver(dns.ResolverConfig{Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resolver.Close() })
	return peer, resolver
}

func TestConfiguredSIPLocationDrivesOrdinaryStatelessUDPDelivery(t *testing.T) {
	nameserver, resolver := newLocationDNSIntegrationResolver(t)
	e := newEndpointTest(t, Config{DNSResolver: resolver})
	t.Cleanup(func() { _ = e.Close() })
	binding := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	defer binding.Release()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	address := udpEndpointTestAddr(peer)
	const host = "configured-udp-wire.test"
	uri := "sip:" + net.JoinHostPort(host, strconv.Itoa(int(address.Port()))) + ";transport=udp"
	out := statelessRequestFixture(t, e, uri, nil)
	results := make(chan StatelessResult, 2)
	_, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{}, func(_ *SendContext, result StatelessResult) bool {
		results <- result
		return false
	})
	if err != nil || !pending {
		t.Fatalf("cold SIP send pending = %t, %v", pending, err)
	}
	seen := map[dns.Type]bool{dns.TypeA: false, dns.TypeAAAA: false}
	for range 2 {
		wire := readLocationDNSIntegrationQuestion(t, nameserver)
		q := wire.query.Questions[0]
		duplicate, expected := seen[q.Type]
		if q.Name != host || q.Class != dns.ClassIN || duplicate || !expected {
			t.Fatalf("explicit port sent unexpected DNS question %+v", q)
		}
		var ip netip.Addr
		if q.Type == dns.TypeA {
			ip = address.Addr()
		}
		seen[q.Type] = true
		answerLocationDNSIntegrationQuestion(t, nameserver, wire, 0, ip)
	}
	sent, _ := readEndpointUDPTest(t, peer)
	if !bytes.Contains(sent, []byte(uri)) {
		t.Fatalf("sent SIP wire lost the prepared Request-URI: %q", sent)
	}
	result := endpointAwait(t, results)
	if result.Err != nil || result.Count != len(sent) {
		t.Fatalf("SIP send result = %+v, want %d delivered bytes", result, len(sent))
	}
	endpointQuiet(t, results)
}

func TestConfiguredSIPLocationFallbackDiagnosticsKeepAdmissionTrace(t *testing.T) {
	nameserver, resolver := newLocationDNSIntegrationResolver(t)
	sink := &loggingTestSink{wake: make(chan struct{}, 1)}
	entered, proceed := make(chan struct{}), make(chan struct{})
	backend := &loggingTestBackend{sink: configuredFallbackBarrierSink{sink, entered, proceed}}
	e := newEndpointTest(t, Config{
		DNSResolver: resolver,
		Logging:     LoggingConfig{Backend: backend, Output: io.Discard, Level: LogDebug},
	})
	t.Cleanup(func() { _ = e.Close() })
	unblock := sync.OnceFunc(func() { close(proceed) })
	t.Cleanup(unblock)
	trace := LogTraceContext{TraceID: strings.Repeat("a", 32), SpanID: strings.Repeat("b", 16), TraceFlags: "01", Valid: true}
	ctx := context.WithValue(t.Context(), loggingTestTraceKey{}, trace)
	const host = "private-dns-location.test"
	results := make(chan locationTestOutcome, 2)
	if err := e.Locate(ctx, RouteTarget{Host: host, Transport: TransportTCP6.Info()}, locationTestRecord(results)); err != nil {
		t.Fatal(err)
	}
	srv := readLocationDNSIntegrationQuestion(t, nameserver)
	if got := srv.query.Questions[0]; got.Name != "_sip._tcp."+host || got.Type != dns.TypeSRV {
		t.Fatalf("unexpected SRV question %+v", got)
	}
	answerLocationDNSIntegrationQuestion(t, nameserver, srv, 3, netip.Addr{})
	fallback := readLocationDNSIntegrationQuestion(t, nameserver)
	if got := fallback.query.Questions[0]; got.Name != host || got.Type != dns.TypeAAAA {
		t.Fatalf("unexpected base-domain question %+v", got)
	}
	addr := netip.MustParseAddr("2001:db8::71")
	answerLocationDNSIntegrationQuestion(t, nameserver, fallback, 0, addr)
	endpointAwait(t, entered)
	unblock()
	result := endpointAwait(t, results)
	want := LocationCandidate{Name: host, Address: netip.AddrPortFrom(addr, 5060), Transport: TransportTCP6}
	if result.err != nil || len(result.candidates) != 1 || result.candidates[0] != want {
		t.Fatalf("fallback outcome = %+v, want %+v", result, want)
	}
	for _, operation := range []string{"dns_fallback", "locate"} {
		record := sink.await(t, operation, loggingOperation("routing", operation))
		if record.level != LogDebug || record.text("trace_id") != trace.TraceID || record.text("span_id") != trace.SpanID {
			t.Fatalf("lost DNS location trace or severity in %+v", record)
		}
		if operation == "dns_fallback" && record.text("error") != "dns_name_error" {
			t.Fatalf("unclassified DNS fallback: %+v", record)
		}
	}
	if got := backend.extractions.Load(); got != 1 {
		t.Fatalf("DNS location extracted the parent context %d times", got)
	}
	requireLogExcludesCanaries(t, sink.snapshot(), host, addr.String(), fallback.source.String())
	endpointQuiet(t, results)
}

type configuredFallbackBarrierSink struct {
	*loggingTestSink
	entered chan struct{}
	proceed <-chan struct{}
}

func (s configuredFallbackBarrierSink) Log(level LogLevel, message string, fields ...LogField) {
	for _, field := range fields {
		if field.Key() == "operation" && field.StringValue() == "dns_fallback" {
			close(s.entered)
			<-s.proceed
			break
		}
	}
	s.loggingTestSink.Log(level, message, fields...)
}

func TestConfiguredSIPLocationCancellationKeepsCallerCauseOpaque(t *testing.T) {
	nameserver, resolver := newLocationDNSIntegrationResolver(t)
	sink := &loggingTestSink{wake: make(chan struct{}, 1)}
	e := newEndpointTest(t, Config{
		DNSResolver: resolver,
		Logging:     LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Output: io.Discard, Level: LogDebug},
	})
	t.Cleanup(func() { _ = e.Close() })
	ctx, cancel := context.WithCancelCause(t.Context())
	t.Cleanup(func() { cancel(nil) })
	const host = "cancel-opaque-dns.test"
	probe := new(loggingApplicationErrorProbe)
	results := make(chan locationTestOutcome, 2)
	if err := e.Locate(ctx, RouteTarget{Host: host, Port: 5060, Transport: TransportTCP6.Info()}, locationTestRecord(results)); err != nil {
		t.Fatal(err)
	}
	question := readLocationDNSIntegrationQuestion(t, nameserver)
	if got := question.query.Questions[0]; got.Name != host || got.Type != dns.TypeAAAA {
		t.Fatalf("unexpected cancellation question: %+v", got)
	}
	cancel(probe)
	result := endpointAwait(t, results)
	cause, ok := result.err.(*logging.OwnedError)                                                            //nolint:errorlint // The cancellation must return the known outer wrapper without consulting error hooks.
	if !ok || cause.Primary != context.Canceled || cause.Secondary != probe || len(result.candidates) != 0 { //nolint:errorlint // Compare both original causes without calling their hooks.
		t.Fatal("configured cancellation lost the caller's cause or included endpoints")
	}
	record := sink.await(t, "configured cancellation", loggingOperation("routing", "locate"))
	if record.level != LogDebug || record.text("error") != "canceled" {
		t.Fatalf("configured cancellation diagnostic = %+v", record)
	}
	if calls := probe.errorCalls.Load() + probe.isCalls.Load() + probe.asCalls.Load() + probe.unwrapCalls.Load(); calls != 0 {
		t.Fatalf("trace classification invoked the caller's error hooks %d times", calls)
	}
	requireLogExcludesCanaries(t, sink.snapshot(), host, loggingApplicationErrorCanary)
}

func TestConfiguredSIPLocationReportsNativeDNSCapacityOnce(t *testing.T) {
	resolver, err := dns.NewResolver(dns.ResolverConfig{Settings: dns.DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resolver.Close() })
	const host = "configured-capacity.test"
	const target = "private-target-capacity.test"
	packet := &dns.Packet{
		Flags: dns.FlagResponse,
		Answers: []dns.Record{{
			Name: "_sip._udp." + host, Class: dns.ClassIN, Type: dns.TypeSRV, TTL: 60,
			SRV: dns.SRVData{Target: target, Port: 5060},
		}},
	}
	for i := range 65 {
		packet.Additionals = append(packet.Additionals, dns.Record{
			Name: target, Class: dns.ClassIN, Type: dns.TypeA, TTL: 60,
			Address: netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)}),
		})
	}
	if err := resolver.Insert(packet, true); err != nil {
		t.Fatal(err)
	}
	sink := &loggingTestSink{wake: make(chan struct{}, 1)}
	e := newEndpointTest(t, Config{
		DNSResolver: resolver,
		Logging:     LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Output: io.Discard, Level: LogDebug},
	})
	t.Cleanup(func() { _ = e.Close() })
	binding := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	defer binding.Release()
	var locations int
	if err := e.Locate(t.Context(), RouteTarget{Host: host}, func(candidates []LocationCandidate, err error) {
		if len(candidates) != 0 || !errors.Is(err, dns.ErrResolverLimit) {
			t.Errorf("location = %v, %v", candidates, err)
		}
		locations++
	}); err != nil || locations != 1 {
		t.Fatalf("cached location capacity admission = %v, completions %d", err, locations)
	}
	record := sink.await(t, "configured location capacity", loggingOperation("routing", "locate"))
	if record.level != LogWarn || record.text("error") != "capacity" {
		t.Fatalf("direct location capacity diagnostic = %+v", record)
	}
	beforeSend := len(sink.snapshot())
	out := statelessRequestFixture(t, e, "sip:"+host+";transport=udp", nil)
	result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{}, nil)
	if err != nil || pending || !errors.Is(result.Err, dns.ErrResolverLimit) {
		t.Fatalf("send result = %+v, pending %t, admission error %v", result, pending, err)
	}
	capacityEvents := 0
	for _, event := range sink.snapshot()[beforeSend:] {
		if event.text("error") == "" {
			continue
		}
		if event.level != LogWarn || event.text("error") != "capacity" || !loggingOperation("stateless", "complete")(event) {
			t.Fatalf("unexpected DNS capacity diagnostic: %+v", event)
		}
		capacityEvents++
	}
	if capacityEvents != 1 {
		t.Fatalf("observed %d capacity events, want one", capacityEvents)
	}
	requireLogExcludesCanaries(t, sink.snapshot(), host, target)
}

func TestConfiguredSIPLocationClipsLargeDirectAnswersAtEndpointLimit(t *testing.T) {
	resolver, err := dns.NewResolver(dns.ResolverConfig{Settings: dns.DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resolver.Close() })
	const host = "many-direct-addresses.test"
	answer := &dns.Packet{Flags: dns.FlagResponse}
	for i := range 65 {
		answer.Answers = append(answer.Answers, dns.Record{
			Name: host, Class: dns.ClassIN, Type: dns.TypeA, TTL: 60,
			Address: netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)}),
		})
	}
	negative := &dns.Packet{Flags: dns.FlagResponse | uint16(dns.RCodeNameError),
		Questions: []dns.Question{{Name: host, Class: dns.ClassIN, Type: dns.TypeAAAA}},
	}
	for _, packet := range []*dns.Packet{answer, negative} {
		if err := resolver.Insert(packet, true); err != nil {
			t.Fatal(err)
		}
	}
	e := newEndpointTest(t, Config{DNSResolver: resolver, Limits: EndpointLimits{LocationCandidates: 2}})
	t.Cleanup(func() { _ = e.Close() })
	results := make(chan locationTestOutcome, 1)
	if err := e.Locate(t.Context(), RouteTarget{Host: host, Port: 5060}, locationTestRecord(results)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-results:
		if got.err != nil || len(got.candidates) != 2 || got.candidates[0].Address.Addr() != answer.Answers[0].Address ||
			got.candidates[1].Address.Addr() != answer.Answers[1].Address {
			t.Fatalf("bounded direct results = %+v", got)
		}
	default:
		t.Fatal("cached bounded direct location did not complete inline")
	}
}
