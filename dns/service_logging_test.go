package dns_test

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/internal/logging"
)

func TestDNSServiceLoggingKeepsAggregateTraceAndPrivateNames(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	if err := server.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	settings := dns.DefaultSettings()
	settings.Servers = []netip.AddrPort{server.LocalAddr().(*net.UDPAddr).AddrPort()}
	backend := new(resolverLogBackend)
	writer := new(resolverFailingWriter)
	resolver, err := dns.NewResolver(dns.ResolverConfig{
		Settings: settings, Logging: dns.LoggingConfig{Backend: backend, Output: writer, Level: logging.Debug},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resolver.Close() })

	const domain = "private-service.test"
	trace := logging.TraceContext{
		TraceID: strings.Repeat("a", 32), SpanID: strings.Repeat("d", 16), TraceFlags: "01", Valid: true,
	}
	ctx := context.WithValue(t.Context(), resolverTraceKey{}, trace)
	cold := make(chan dns.ServiceResult, 1)
	service, err := resolver.ResolveService(ctx, "_sample._udp.", domain, 5060, dns.ServiceOptions{}, func(result dns.ServiceResult) {
		cold <- result
	})
	if err != nil || service == nil {
		t.Fatalf("cold service = %v, %v", service, err)
	}
	var message [512]byte
	n, source, err := server.ReadFromUDPAddrPort(message[:])
	if err != nil {
		t.Fatal(err)
	}
	reply := append([]byte(nil), message[:n]...)
	reply[2] |= 0x80
	reply[7], reply[11] = 1, 1
	port := uint16(5080)
	target := dnsWireName("private-target", "test")
	srv := append([]byte{0, 1, 0, 2, byte(port >> 8), byte(port)}, target...)
	reply = dnsWireRecord(reply, dnsWirePointer(12), uint16(dns.TypeSRV), uint16(dns.ClassIN), 60, srv)
	reply = dnsWireRecord(reply, target, uint16(dns.TypeA), uint16(dns.ClassIN), 30, []byte{192, 0, 2, 17})
	if _, err := server.WriteToUDPAddrPort(reply, source); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-cold:
		if result.Err != nil || len(result.Endpoints) != 1 || result.Endpoints[0].Port != port {
			t.Fatalf("cold service result = %+v", result)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("cold service did not complete")
	}

	trace.SpanID = strings.Repeat("e", 16)
	ctx = context.WithValue(t.Context(), resolverTraceKey{}, trace)
	inline := false
	service, err = resolver.ResolveService(ctx, "_sample._udp.", domain, 5060, dns.ServiceOptions{}, func(result dns.ServiceResult) {
		inline = result.Err == nil && len(result.Endpoints) == 1
	})
	if err != nil || service != nil || !inline {
		t.Fatalf("cached service = %v, %v, inline result = %v", service, err, inline)
	}
	if err := resolver.Close(); err != nil {
		t.Fatal(err)
	}
	checkServiceDiagnosticEvents(t, backend, writer, trace, domain, source.String())
}

func checkServiceDiagnosticEvents(t *testing.T, backend *resolverLogBackend, writer *resolverFailingWriter, trace logging.TraceContext, domain, source string) {
	t.Helper()
	wantSpans := map[string]bool{strings.Repeat("d", 16): true, trace.SpanID: true}
	for _, event := range backend.events {
		values := make(map[string]string)
		for _, field := range event {
			value := field.StringValue()
			for _, secret := range []string{domain, "private-target.test", "192.0.2.17", source, "_sample._udp"} {
				if strings.Contains(value, secret) {
					t.Fatalf("published private DNS service field %q", field.Key())
				}
			}
			values[field.Key()] = value
		}
		if values["operation"] == "service_complete" {
			if values["trace_id"] != trace.TraceID || !wantSpans[values["span_id"]] || values["outcome"] != "answered" {
				t.Fatalf("unexpected service diagnostic: %+v", values)
			}
			delete(wantSpans, values["span_id"])
		}
	}
	if len(wantSpans) != 0 || backend.captures.Load() != 2 || writer.writes != len(backend.events) {
		t.Fatalf("service diagnostic mismatches: pending spans %v, context captures %d, writes %d, events %d",
			wantSpans, backend.captures.Load(), writer.writes, len(backend.events))
	}
}
