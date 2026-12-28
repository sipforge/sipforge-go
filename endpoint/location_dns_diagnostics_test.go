package endpoint

import (
	"io"
	"net/netip"
	"testing"

	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/internal/logging"
)

func TestConfiguredLocationDefersFallbackDiagnosticWithTrace(t *testing.T) {
	resolver, err := dns.NewResolver(dns.ResolverConfig{Settings: dns.DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resolver.Close() })
	const host = "cached-fallback.test"
	address := netip.MustParseAddr("192.0.2.1")
	for _, packet := range []*dns.Packet{
		{Flags: dns.FlagResponse | uint16(dns.RCodeNameError), Questions: []dns.Question{
			{Name: "_sip._udp." + host, Type: dns.TypeSRV, Class: dns.ClassIN},
		}},
		{Flags: dns.FlagResponse, Answers: []dns.Record{
			{Name: host, Type: dns.TypeA, Class: dns.ClassIN, Address: address},
		}},
		{Flags: dns.FlagResponse | uint16(dns.RCodeNameError), Questions: []dns.Question{
			{Name: host, Type: dns.TypeAAAA, Class: dns.ClassIN},
		}},
	} {
		if err := resolver.Insert(packet, true); err != nil {
			t.Fatal(err)
		}
	}
	sink := new(loggingTestSink)
	e := newEndpointTest(t, Config{
		DNSResolver: resolver,
		Logging:     LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Level: LogDebug, Output: io.Discard},
	})
	t.Cleanup(func() { _ = e.Close() })
	trace := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingChildSpanID, TraceFlags: "01", Valid: true}
	batch := new(logging.Deferred)
	defer batch.Release()
	completed := false
	err = e.locate(t.Context(), RouteTarget{Host: host}, func(candidates []LocationCandidate, err error) {
		completed = true
		if err != nil || len(candidates) != 1 || candidates[0].Address != netip.AddrPortFrom(address, 5060) {
			t.Fatalf("cached fallback result = %+v, %v", candidates, err)
		}
	}, false, &trace, false, batch)
	if err != nil || !completed {
		t.Fatalf("cached location did not complete inline: %t, %v", completed, err)
	}
	isFallback := loggingOperation("routing", "dns_fallback")
	for _, record := range sink.snapshot() {
		if isFallback(record) {
			t.Fatal("fallback reached the sink before the diagnostic batch released")
		}
	}
	batch.Release()
	var fallback []loggingTestRecord
	for _, record := range sink.snapshot() {
		if isFallback(record) {
			fallback = append(fallback, record)
		}
	}
	if len(fallback) != 1 || fallback[0].text("error") != "dns_name_error" {
		t.Fatalf("fallback diagnostics = %+v", fallback)
	}
	requireLoggingTrace(t, fallback[0], trace)
}
