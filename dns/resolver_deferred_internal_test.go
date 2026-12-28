package dns

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/internal/logging"
)

type deferredResolverBackend struct {
	captures int
	enabled  int
	records  []map[string]string
}

func (b *deferredResolverBackend) NewLoggingSink(logging.Config) (logging.Sink, error) {
	return b, nil
}

func (b *deferredResolverBackend) TraceContext(context.Context) logging.TraceContext {
	b.captures++
	return logging.TraceContext{
		TraceID: strings.Repeat("d", 32), SpanID: strings.Repeat("e", 16), TraceFlags: "01", Valid: true,
	}
}

func (b *deferredResolverBackend) Enabled(logging.Level) bool {
	b.enabled++
	return true
}

func (b *deferredResolverBackend) Log(_ logging.Level, _ string, fields ...logging.Field) {
	values := make(map[string]string, len(fields))
	for _, field := range fields {
		values[field.Key()] = field.StringValue()
	}
	b.records = append(b.records, values)
}

func TestDeferredResolverCacheAndCapacityPreserveInlineCompletion(t *testing.T) {
	trace := logging.TraceContext{
		TraceID: strings.Repeat("a", 32), SpanID: strings.Repeat("b", 16), TraceFlags: "01", Valid: true,
	}
	for _, test := range []struct {
		name  string
		trace logging.TraceContext
	}{
		{"without-admission-trace", logging.TraceContext{}},
		{"with-admission-trace", trace},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, backend := newDeferredResolverTest(t)
			const prefix, domain, target = "_sip._udp.", "private.example.test", "edge.example.test"
			addr := netip.MustParseAddr("192.0.2.17")
			insertDeferredResolverRecords(t, r,
				Record{Name: target, Type: TypeA, Class: ClassIN, Address: addr},
				Record{Name: prefix + domain, Type: TypeSRV, Class: ClassIN, SRV: SRVData{Target: target, Port: 5080}},
			)
			batch := new(logging.Deferred)
			ctx := logging.WithDeferred(logging.WithCapturedTrace(t.Context(), test.trace), batch)
			addressesCalled := false
			if err := r.ResolveAddressFamily(ctx, target, ServiceIPv4, func(addrs []netip.Addr, err error) {
				addressesCalled = true
				if err != nil || !slices.Equal(addrs, []netip.Addr{addr}) {
					t.Errorf("cached addresses = %v, %v", addrs, err)
				}
			}); err != nil || !addressesCalled {
				t.Fatalf("cached address submission = %v, inline callback = %v", err, addressesCalled)
			}
			serviceCalled := false
			service, err := r.ResolveService(ctx, prefix, domain, 5060, ServiceOptions{}, func(result ServiceResult) {
				serviceCalled = true
				if result.Err != nil || len(result.Endpoints) != 1 || result.Endpoints[0].Port != 5080 ||
					!slices.Equal(result.Endpoints[0].Addresses, []netip.Addr{addr}) {
					t.Errorf("cached service = %+v", result)
				}
			})
			if err != nil || service != nil || !serviceCalled {
				t.Fatalf("cached service submission = %v, %v, inline callback = %v", service, err, serviceCalled)
			}
			// Simulate full subscriber ownership without allocating cold exchanges.
			r.slots = maxResolverSubscriptions
			q, err := r.Submit(ctx, target, TypeA, func(QueryResult) { t.Error("rejected query ran its callback") })
			r.slots = 0
			if !errors.Is(err, ErrResolverLimit) || q != nil {
				t.Fatalf("capacity rejection = %v, %v", q, err)
			}
			if backend.captures != 0 || backend.enabled != 0 || len(backend.records) != 0 {
				t.Fatalf("protected DNS touched its backend before release: %+v", backend)
			}
			batch.Release()
			wantOperations := []string{"cache_hit", "cache_hit", "cache_hit", "service_complete", "submit"}
			if backend.captures != 0 || len(backend.records) != len(wantOperations) {
				t.Fatalf("released DNS diagnostics = %+v", backend)
			}
			for i, event := range backend.records {
				if event["operation"] != wantOperations[i] || event["trace_id"] != test.trace.TraceID ||
					event["span_id"] != test.trace.SpanID || event["trace_flags"] != test.trace.TraceFlags {
					t.Fatalf("diagnostic %d = %v", i, event)
				}
				for _, value := range event {
					if strings.Contains(value, domain) || strings.Contains(value, target) || strings.Contains(value, addr.String()) {
						t.Fatalf("private DNS data in diagnostic %v", event)
					}
				}
			}
		})
	}
}

func TestDeferredResolverDiagnosticsRespectShutdown(t *testing.T) {
	r, backend := newDeferredResolverTest(t)
	const name = "private.example.test"
	insertDeferredResolverRecords(t, r, Record{Name: name, Type: TypeA, Class: ClassIN, Address: netip.MustParseAddr("192.0.2.17")})
	batch := new(logging.Deferred)
	ctx := logging.WithDeferred(t.Context(), batch)
	if _, err := r.Submit(ctx, name, TypeA, func(result QueryResult) {
		if result.Err != nil {
			t.Errorf("cached query = %v", result.Err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	batch.Release()
	if backend.captures != 0 || backend.enabled != 1 || len(backend.records) != 1 || backend.records[0]["operation"] != "close" {
		t.Fatalf("diagnostics emitted after resolver shutdown: %+v", backend)
	}
}

func newDeferredResolverTest(t *testing.T) (*Resolver, *deferredResolverBackend) {
	t.Helper()
	backend := new(deferredResolverBackend)
	r, err := NewResolver(ResolverConfig{
		Settings: DefaultSettings(), Logging: LoggingConfig{Backend: backend, Output: io.Discard, Level: logging.Debug},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	backend.enabled, backend.records = 0, nil
	return r, backend
}

func insertDeferredResolverRecords(t *testing.T, r *Resolver, records ...Record) {
	t.Helper()
	for _, record := range records {
		if err := r.Insert(&Packet{Flags: FlagResponse, Answers: []Record{record}}, true); err != nil {
			t.Fatal(err)
		}
	}
}
