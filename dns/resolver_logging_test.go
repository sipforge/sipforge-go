package dns_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/internal/logging"
)

type resolverTraceKey struct{}

type resolverLogBackend struct {
	mu       sync.Mutex
	writer   io.Writer
	events   [][]logging.Field
	captures atomic.Int64
}

func (b *resolverLogBackend) NewLoggingSink(cfg logging.Config) (logging.Sink, error) {
	b.writer = cfg.Output
	return b, nil
}

func (b *resolverLogBackend) TraceContext(ctx context.Context) logging.TraceContext {
	b.captures.Add(1)
	trace, _ := ctx.Value(resolverTraceKey{}).(logging.TraceContext)
	return trace
}

func (*resolverLogBackend) Enabled(logging.Level) bool { return true }

func (b *resolverLogBackend) Log(_ logging.Level, message string, fields ...logging.Field) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, append([]logging.Field(nil), fields...))
	_, _ = io.WriteString(b.writer, message)
}

type resolverFailingWriter struct {
	writes int
}

func (w *resolverFailingWriter) Write([]byte) (int, error) {
	w.writes++
	return 0, errors.New("private output failure")
}

func TestConfiguredDNSDefaultLoggingIsSilent(t *testing.T) {
	writer := new(resolverFailingWriter)
	r, err := dns.NewResolver(dns.ResolverConfig{Logging: dns.LoggingConfig{Output: writer}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if writer.writes != 0 {
		t.Fatalf("disabled diagnostics wrote %d times", writer.writes)
	}
}

func TestConfiguredDNSLoggingCapturesOverloadTraceOnce(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	settings := dns.DefaultSettings()
	settings.Servers = []netip.AddrPort{server.LocalAddr().(*net.UDPAddr).AddrPort()}
	settings.RetryDelay = time.Minute
	backend := new(resolverLogBackend)
	r, err := dns.NewResolver(dns.ResolverConfig{
		Settings: settings, Logging: dns.LoggingConfig{Backend: backend, Output: io.Discard},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	trace := logging.TraceContext{TraceID: strings.Repeat("a", 32), SpanID: strings.Repeat("b", 16), TraceFlags: "01", Valid: true}
	ctx := context.WithValue(t.Context(), resolverTraceKey{}, trace)
	for range 2048 {
		before := backend.captures.Load()
		query, err := r.Submit(ctx, "pending.example", dns.TypeA, func(dns.QueryResult) {})
		if !errors.Is(err, dns.ErrResolverLimit) {
			if err != nil || query == nil {
				t.Fatalf("submit = %v, %v", query, err)
			}
			continue
		}
		if got := backend.captures.Load() - before; got != 1 {
			t.Fatalf("overload extracted context %d times, want one", got)
		}
		backend.mu.Lock()
		defer backend.mu.Unlock()
		for _, fields := range backend.events {
			values := make(map[string]string)
			for _, field := range fields {
				values[field.Key()] = field.StringValue()
			}
			if values["operation"] == "submit" && values["error"] == "capacity" && values["trace_id"] == trace.TraceID {
				return
			}
		}
		t.Fatal("overload event lacks the admission trace")
	}
	t.Fatal("resolver did not reach its admission limit")
}

func TestConfiguredDNSLoggingTracePrivacyAndWriterFailure(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	if err := server.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer := server.LocalAddr().(*net.UDPAddr).AddrPort()
	settings := dns.DefaultSettings()
	settings.Servers = []netip.AddrPort{peer}
	backend := new(resolverLogBackend)
	writer := new(resolverFailingWriter)
	r, err := dns.NewResolver(dns.ResolverConfig{
		Settings: settings, Logging: dns.LoggingConfig{Backend: backend, Output: writer, Level: logging.Debug},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })

	trace := logging.TraceContext{TraceID: strings.Repeat("a", 32), SpanID: strings.Repeat("b", 16), TraceFlags: "01", Valid: true}
	ctx := context.WithValue(t.Context(), resolverTraceKey{}, trace)
	const queryName = "private-resolver-canary.example"
	cold := make(chan dns.QueryResult, 1)
	handle, err := r.Submit(ctx, queryName, dns.TypeA, func(result dns.QueryResult) { cold <- result })
	if err != nil || handle == nil {
		t.Fatalf("cold submit returned %v, %v", handle, err)
	}
	var wire [512]byte
	length, source, err := server.ReadFromUDPAddrPort(wire[:])
	if err != nil {
		t.Fatal(err)
	}
	reply := append([]byte(nil), wire[:length]...)
	reply[2] |= 0x80
	reply[7] = 1
	reply = dnsWireRecord(reply, dnsWirePointer(12), 1, 1, 30, []byte{192, 0, 2, 68})
	reply[0] ^= 0x80
	if _, err := server.WriteToUDPAddrPort(reply, source); err != nil {
		t.Fatal(err)
	}
	reply[0] ^= 0x80
	if _, err := server.WriteToUDPAddrPort(reply, source); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-cold:
		if result.Err != nil || result.Packet == nil || len(result.Packet.Answers) != 1 {
			t.Fatalf("cold result = %+v", result)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("cold query did not complete")
	}

	inline := false
	trace.SpanID = strings.Repeat("c", 16)
	ctx = context.WithValue(t.Context(), resolverTraceKey{}, trace)
	handle, err = r.Submit(ctx, queryName, dns.TypeA, func(result dns.QueryResult) {
		inline = result.Err == nil && result.Packet != nil
	})
	if err != nil || handle != nil || !inline {
		t.Fatalf("cache submission = %v, %v, inline result = %v", handle, err, inline)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	checkResolverLogEvents(t, backend, writer, trace, queryName, peer.String(), source.String())
}

func checkResolverLogEvents(t *testing.T, backend *resolverLogBackend, writer *resolverFailingWriter, trace logging.TraceContext, secrets ...string) {
	t.Helper()
	want := map[string]string{
		"start": "", "query_complete": strings.Repeat("b", 16), "cache_hit": trace.SpanID,
		"reply_rejected": strings.Repeat("b", 16), "close": "",
	}
	secrets = append(secrets, "private output failure")
	for _, event := range backend.events {
		fields := make(map[string]string)
		for _, field := range event {
			value := field.StringValue()
			fields[field.Key()] = value
			for _, secret := range secrets {
				if strings.Contains(value, secret) {
					t.Fatalf("DNS diagnostics disclosed %q in field %q", secret, field.Key())
				}
			}
		}
		operation := fields["operation"]
		span, tracked := want[operation]
		if !tracked {
			continue
		}
		if fields["component"] != "dns" || fields["span_id"] != span {
			t.Fatalf("wrong diagnostic for %s: %+v", operation, fields)
		}
		if span != "" && fields["trace_id"] != trace.TraceID {
			t.Fatalf("missing trace correlation for %s: %+v", operation, fields)
		}
		delete(want, operation)
	}
	if len(want) != 0 || writer.writes != len(backend.events) {
		t.Fatalf("missing diagnostics or recursive logging: missing %v, writes %d, events %d",
			want, writer.writes, len(backend.events))
	}
}
