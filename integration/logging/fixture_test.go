package logging_test

import (
	"context"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/transport"
)

type loggingTestTraceKey struct{}

type loggingTestRecord struct {
	level   sipforge.LogLevel
	message string
	fields  []sipforge.LogField
}

func (record loggingTestRecord) text(key string) string {
	for _, field := range record.fields {
		if field.Key() == key {
			return field.StringValue()
		}
	}
	return ""
}

func (record loggingTestRecord) has(key string) bool {
	return slices.ContainsFunc(record.fields, func(field sipforge.LogField) bool {
		return field.Key() == key
	})
}

func (record loggingTestRecord) integer(key string) (int64, bool) {
	for _, field := range record.fields {
		if field.Key() == key && field.Kind() == sipforge.LogInt64Field {
			return field.Int64Value(), true
		}
	}
	return 0, false
}

type loggingTestSink struct {
	mu      sync.Mutex
	records []loggingTestRecord
	wake    chan struct{}
}

func (s *loggingTestSink) Enabled(sipforge.LogLevel) bool { return true }

func (s *loggingTestSink) Log(level sipforge.LogLevel, message string, fields ...sipforge.LogField) {
	s.mu.Lock()
	s.records = append(s.records, loggingTestRecord{level, message, slices.Clone(fields)})
	s.mu.Unlock()
	if s.wake != nil {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (s *loggingTestSink) snapshot() []loggingTestRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.records)
}

func (s *loggingTestSink) await(t *testing.T, description string, match func(loggingTestRecord) bool) loggingTestRecord {
	t.Helper()
	deadline := time.NewTimer(loggingWait)
	defer deadline.Stop()
	for {
		for _, record := range s.snapshot() {
			if match(record) {
				return record
			}
		}
		select {
		case <-s.wake:
		case <-deadline.C:
			records := s.snapshot()
			t.Fatalf("no %s; have %d records: %+v", description, len(records), records)
		}
	}
}

type loggingTestBackend struct {
	sink        sipforge.LoggingSink
	err         error
	calls       atomic.Int64
	extractions atomic.Int64
}

func (b *loggingTestBackend) NewLoggingSink(sipforge.LoggingConfig) (sipforge.LoggingSink, error) {
	b.calls.Add(1)
	return b.sink, b.err
}

func (b *loggingTestBackend) TraceContext(ctx context.Context) sipforge.LogTraceContext {
	b.extractions.Add(1)
	if ctx != nil {
		switch value := ctx.Value(loggingTestTraceKey{}).(type) {
		case sipforge.LogTraceContext:
			return value
		case *atomic.Pointer[sipforge.LogTraceContext]:
			if current := value.Load(); current != nil {
				return *current
			}
		}
	}
	return sipforge.LogTraceContext{}
}

const (
	loggingParentTraceID = "00112233445566778899aabbccddeeff"
	loggingParentSpanID  = "0102030405060708"
	loggingChildSpanID   = "abcdef0405060708"
)

func requireLoggingTrace(t *testing.T, record loggingTestRecord, want sipforge.LogTraceContext) {
	t.Helper()
	if !want.Valid {
		if record.has("trace_id") || record.has("span_id") || record.has("trace_flags") {
			t.Fatalf("unexpected trace on record %+v", record)
		}
		return
	}
	if record.text("trace_id") != want.TraceID || record.text("span_id") != want.SpanID ||
		record.text("trace_flags") != want.TraceFlags {
		t.Fatalf("trace on record %+v, want %+v", record, want)
	}
}

func loggingOperation(component, operation string) func(loggingTestRecord) bool {
	return func(record loggingTestRecord) bool {
		return record.text("component") == component && record.text("operation") == operation
	}
}

func requireLogExcludesCanaries(t *testing.T, records []loggingTestRecord, canaries ...string) {
	t.Helper()
	for _, record := range records {
		for _, canary := range canaries {
			if strings.Contains(record.message, canary) || slices.ContainsFunc(record.fields, func(field sipforge.LogField) bool {
				return strings.Contains(field.Key(), canary) || strings.Contains(field.StringValue(), canary)
			}) {
				t.Errorf("log record leaked %q: %+v", canary, record)
			}
		}
		for _, key := range []string{"call_id", "branch", "local_tag", "remote_tag", "request_uri", "peer", "authorization", "body"} {
			if record.has(key) {
				t.Errorf("unexpected sensitive field %q on record %+v", key, record)
			}
		}
	}
}

const loggingWait = 3 * time.Second

var loggingBind = netip.MustParseAddrPort("127.0.0.1:0")

func newLoggingIntegrationEndpoint(t *testing.T, name string) (*sipforge.Endpoint, *loggingTestSink) {
	t.Helper()
	sink := &loggingTestSink{wake: make(chan struct{}, 1)}
	e, err := sipforge.NewEndpoint(sipforge.Config{
		Name: name, EnableTransactions: true,
		Logging: sipforge.LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Level: sipforge.LogDebug, Output: io.Discard},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e, sink
}

func startLoggingUDP(t *testing.T, e *sipforge.Endpoint) *sipforge.Transport {
	t.Helper()
	tr, err := e.StartUDP(loggingBind, transport.UDPOptions{})
	if err != nil || tr == nil {
		t.Fatalf("StartUDP(%v) = %v, %v", loggingBind, tr, err)
	}
	return tr
}

func newLoggingUDPPeer(t *testing.T) *net.UDPConn {
	t.Helper()
	peer, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(loggingBind))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer
}

func registerLoggingModule(t *testing.T, e *sipforge.Endpoint, module sipforge.Module) {
	t.Helper()
	if id, err := e.RegisterModule(module); id == 0 || err != nil {
		t.Fatalf("RegisterModule(%q) = %d, %v", module.Name, id, err)
	}
}

func awaitLoggingEvent[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	deadline := time.NewTimer(loggingWait)
	defer deadline.Stop()
	select {
	case value := <-events:
		return value
	case <-deadline.C:
		t.Fatal("waiting for endpoint progress timed out")
		var zero T
		return zero
	}
}
