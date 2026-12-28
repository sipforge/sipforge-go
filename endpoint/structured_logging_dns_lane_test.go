package endpoint

import (
	"context"
	"io"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/sip"
)

type blockedNativeDNSLogSink struct {
	loggingTestSink
	entered chan loggingTestRecord
	release chan struct{}
}

func (s *blockedNativeDNSLogSink) Log(level LogLevel, message string, fields ...LogField) {
	record := loggingTestRecord{level, message, fields}
	if loggingOperation("dns", "cache_hit")(record) {
		select {
		case s.entered <- loggingTestRecord{level, message, slices.Clone(fields)}:
		default:
		}
		<-s.release
	}
	s.loggingTestSink.Log(level, message, fields...)
}

type blockedNativeDNSFixture struct {
	endpoint *Endpoint
	requests <-chan *ReceiveContext
	sink     *blockedNativeDNSLogSink
	backend  *loggingTestBackend
}

func newBlockedNativeDNSFixture(t *testing.T, host string, relay netip.Addr) blockedNativeDNSFixture {
	t.Helper()
	sink := &blockedNativeDNSLogSink{
		entered: make(chan loggingTestRecord, 1),
		release: make(chan struct{}),
	}
	dnsBackend := &loggingTestBackend{sink: sink}
	resolver, err := dns.NewResolver(dns.ResolverConfig{
		Settings: dns.DefaultSettings(),
		Logging:  dns.LoggingConfig{Backend: dnsBackend, Level: LogDebug, Output: io.Discard},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resolver.Close() })
	for _, packet := range []*dns.Packet{
		{Flags: dns.FlagResponse, Answers: []dns.Record{
			{Name: host, Class: dns.ClassIN, Type: dns.TypeA, TTL: 60, Address: relay},
		}},
		{Flags: dns.FlagResponse | uint16(dns.RCodeNameError), Questions: []dns.Question{
			{Name: host, Class: dns.ClassIN, Type: dns.TypeAAAA},
		}},
	} {
		if err := resolver.Insert(packet, true); err != nil {
			t.Fatal(err)
		}
	}

	e := newEndpointTest(t, Config{
		DNSResolver: resolver, EnableTransactions: true,
		TransactionTimers: TransactionTimers{T1: 2 * time.Second, T2: 4 * time.Second, TD: 8 * time.Second},
		Logging:           LoggingConfig{Backend: &loggingTestBackend{sink: &loggingTestSink{}}, Level: LogDebug, Output: io.Discard},
	})
	requests := make(chan *ReceiveContext, 4)
	registerEndpointDispatchTest(t, e, Module{
		Name: "native-dns-lane", Priority: 10,
		ReceiveRequest: func(in *ReceiveContext) bool {
			owned, _ := in.Clone()
			requests <- owned
			return true
		},
	})
	t.Cleanup(func() {
		_ = e.Close()
		close(requests)
		for in := range requests {
			if in != nil {
				in.Release()
			}
		}
	})
	return blockedNativeDNSFixture{endpoint: e, requests: requests, sink: sink, backend: dnsBackend}
}

func TestStructuredLoggingNativeDNSCacheReleasesServerTransactionLane(t *testing.T) {
	const (
		host   = "relay.example.test"
		callID = "native-dns-lane-private@example.test"
		branch = "z9hG4bK-private-dns-lane"
	)
	sender := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	recipient := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	recipientAddr := udpEndpointTestAddr(recipient)
	fixture := newBlockedNativeDNSFixture(t, host, recipientAddr.Addr())
	e, sink := fixture.endpoint, fixture.sink
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	defer transport.Release()
	sentBy := recipientAddr.String() + ";maddr=" + host
	writeEndpointUDPTest(t, sender, transport.LocalAddr(),
		transactionIndexRequest("OPTIONS", branch, sentBy, "native-dns-lane-tag", "", callID, 27))
	tx, in, _ := nonInviteServerTestRegister(t, e, fixture.requests)
	route, err := in.ResponseRoute()
	if err != nil || route.ImmediatePeer.IsValid() || route.Target.Host != host || route.Target.Port != recipientAddr.Port() {
		t.Fatalf("routed Via = %+v, %v; want maddr hostname at %d with no immediate peer", route, err, recipientAddr.Port())
	}
	held := tx.Retain()
	if held == nil {
		t.Fatal("could not retain server transaction")
	}
	t.Cleanup(held.Release)
	out := nonInviteServerTestResponse(t, e, in, 200, "")

	type sendOutcome struct {
		result  TransportSendResult
		pending bool
		err     error
	}
	trace := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingChildSpanID, TraceFlags: "01", Valid: true}
	ctx := context.WithValue(t.Context(), loggingTestTraceKey{}, trace)
	sent := make(chan sendOutcome, 1)
	sendDone := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(sink.release) })
	go func() {
		defer close(sendDone)
		result, pending, err := tx.SendResponse(ctx, out)
		sent <- sendOutcome{result, pending, err}
	}()
	defer func() {
		unblock()
		endpointAwait(t, sendDone)
		if t.Failed() {
			select {
			case got := <-sent:
				t.Logf("response send settled with %d bytes, pending = %t, write error = %v, admission error = %v",
					got.result.Count, got.pending, got.result.Err, got.err)
			default:
			}
		}
	}()

	record := endpointAwait(t, sink.entered)
	terminated := make(chan error, 1)
	terminationDone := make(chan struct{})
	go func() {
		defer close(terminationDone)
		terminated <- held.Terminate(503)
	}()
	defer func() {
		unblock()
		endpointAwait(t, terminationDone)
	}()
	select {
	case err := <-terminated:
		if err != nil {
			t.Fatalf("terminate transaction while DNS cache diagnostic is blocked: %v", err)
		}
	case <-time.After(endpointTestWait):
		t.Fatal("blocked DNS cache diagnostic prevented server transaction termination")
	}
	if state := held.Info().State; state != TransactionDestroyed {
		t.Fatalf("transaction state after termination = %v, want destroyed", state)
	}

	wire := requireNonInviteServerUDPResponse(t, recipient, transport, callID, "200 OK", nil)
	requireEndpointUDPQuiet(t, sender)
	if record.level != LogDebug {
		t.Fatalf("DNS cache-hit diagnostic level = %v, want Debug", record.level)
	}
	requireLoggingTrace(t, record, trace)
	if got := fixture.backend.extractions.Load(); got != 0 {
		t.Fatalf("native DNS route invoked resolver backend trace extraction %d times", got)
	}

	unblock()
	got := endpointAwait(t, sent)
	if got.err != nil || got.result.Err != nil || got.pending || got.result.Count != len(wire) || out.Message() != nil {
		t.Fatalf("cached response send = %+v, retained draft = %t; want inline success for %d bytes", got, out.Message() != nil, len(wire))
	}
	var answered, nameError int
	records := sink.snapshot()
	for _, record := range records {
		if !loggingOperation("dns", "cache_hit")(record) {
			continue
		}
		requireLoggingTrace(t, record, trace)
		switch record.text("outcome") {
		case "answered":
			answered++
		case "name_error":
			nameError++
		}
	}
	if answered != 1 || nameError != 1 {
		t.Fatalf("cache diagnostics: answered = %d, name_error = %d; want one of each", answered, nameError)
	}
	requireLogExcludesCanaries(t, records, host, callID, branch)
}

func TestStructuredLoggingNativeDNSNestedCancelReleasesOuterTransactionLane(t *testing.T) {
	const (
		host     = "cancel-relay.example.test"
		branch   = "z9hG4bK-private-nested-dns-lane"
		sequence = 37
	)
	sender := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	relay := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	relayAddr := udpEndpointTestAddr(relay)
	fixture := newBlockedNativeDNSFixture(t, host, relayAddr.Addr())
	e, sink := fixture.endpoint, fixture.sink
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	defer transport.Release()
	sentBy := relayAddr.String()

	writeEndpointUDPTest(t, sender, transport.LocalAddr(),
		inviteCancelServerRequest("INVITE", branch, sentBy+";maddr="+host, sequence))
	in := inviteServerTransportReceive(t, fixture.requests)
	inviteRoute, err := in.ResponseRoute()
	if err != nil || inviteRoute.ImmediatePeer.IsValid() || inviteRoute.Target.Host != host || inviteRoute.Target.Port != relayAddr.Port() {
		t.Fatalf("INVITE response route = %+v, %v; want maddr hostname at relay port", inviteRoute, err)
	}
	inviteEvents := make(chan transactionIndexEvent, 16)
	invite := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, transactionIndexOwner(inviteEvents))
	if err := invite.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	inviteServerTransportEvent(t, invite, inviteEvents, TransactionReceive, TransactionNull, TransactionTrying, 0)

	writeEndpointUDPTest(t, sender, transport.LocalAddr(), inviteCancelServerRequest("CANCEL", branch, sentBy, sequence))
	cancel := inviteServerTransportReceive(t, fixture.requests)
	cancelRoute, err := cancel.ResponseRoute()
	if err != nil || cancelRoute.ImmediatePeer != udpEndpointTestAddr(sender) {
		t.Fatalf("CANCEL response route = %+v, %v; want immediate reply to sender", cancelRoute, err)
	}

	type cancelOutcome struct {
		result  TransportSendResult
		pending bool
		err     error
	}
	retained := make(chan *Transaction, 1)
	options := StatefulResponseOptions{
		OnEvent: func(tx *Transaction, event TransactionEvent) {
			if event.Kind == TransactionReceive {
				retained <- tx.Retain()
			}
		},
	}
	replied := make(chan cancelOutcome, 1)
	replyDone := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(sink.release) })
	go func() {
		defer close(replyDone)
		result, pending, err := e.RespondToCancel(t.Context(), cancel, options)
		replied <- cancelOutcome{result, pending, err}
	}()
	defer func() {
		unblock()
		endpointAwait(t, replyDone)
		select {
		case tx := <-retained:
			tx.Release()
		default:
		}
	}()
	outer := endpointAwait(t, retained)
	if outer == nil {
		t.Fatal("could not retain CANCEL transaction")
	}
	t.Cleanup(outer.Release)
	endpointAwait(t, sink.entered)

	terminated := make(chan error, 1)
	terminationDone := make(chan struct{})
	go func() {
		defer close(terminationDone)
		terminated <- outer.Terminate(503)
	}()
	defer func() {
		unblock()
		endpointAwait(t, terminationDone)
	}()
	select {
	case err := <-terminated:
		if err != nil {
			t.Fatalf("terminate CANCEL while its nested INVITE DNS diagnostic is blocked: %v", err)
		}
	case <-time.After(endpointTestWait):
		t.Fatal("nested INVITE DNS diagnostic prevented outer CANCEL transaction termination")
	}
	if info := outer.Info(); info.State != TransactionDestroyed || info.Method.Kind() != sip.MethodCancel {
		t.Fatalf("outer transaction after termination = %+v, want destroyed CANCEL", info)
	}

	cancelWire := readInviteServerTransportUDP(t, sender, transport)
	cancelResponse := requireInviteCancelResponse(t, cancelWire, 200, sip.MethodCancel, sequence)
	inviteWire := readInviteServerTransportUDP(t, relay, transport)
	inviteResponse := requireInviteCancelResponse(t, inviteWire, 487, sip.MethodInvite, sequence)
	if tag := preparedTag(t, cancelResponse, sip.HeaderTo); tag == "" || tag != preparedTag(t, inviteResponse, sip.HeaderTo) {
		t.Fatal("CANCEL 200 and INVITE 487 did not share the selected To tag")
	}
	inviteServerTransportEvent(t, invite, inviteEvents, TransactionTransmit, TransactionTrying, TransactionCompleted, 487)

	unblock()
	got := endpointAwait(t, replied)
	if got.err != nil || got.result.Err != nil || got.pending || got.result.Count != len(cancelWire) {
		t.Fatalf("respond to CANCEL = %d bytes, pending = %t, write error = %v, admission error = %v; want inline success for %d bytes",
			got.result.Count, got.pending, got.result.Err, got.err, len(cancelWire))
	}
}
