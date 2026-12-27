package endpoint

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type loggingTestTraceKey struct{}

type loggingTestRecord struct {
	level   LogLevel
	message string
	fields  []LogField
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
	return slices.ContainsFunc(record.fields, func(field LogField) bool {
		return field.Key() == key
	})
}

func (record loggingTestRecord) integer(key string) (int64, bool) {
	for _, field := range record.fields {
		if field.Key() == key && field.Kind() == LogInt64Field {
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

func (s *loggingTestSink) Enabled(LogLevel) bool { return true }

func (s *loggingTestSink) Log(level LogLevel, message string, fields ...LogField) {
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
	deadline := time.NewTimer(endpointTestWait)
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
	sink        LoggingSink
	err         error
	calls       atomic.Int64
	extractions atomic.Int64
}

func (b *loggingTestBackend) NewLoggingSink(LoggingConfig) (LoggingSink, error) {
	b.calls.Add(1)
	return b.sink, b.err
}

func (b *loggingTestBackend) TraceContext(ctx context.Context) LogTraceContext {
	b.extractions.Add(1)
	if ctx != nil {
		switch value := ctx.Value(loggingTestTraceKey{}).(type) {
		case LogTraceContext:
			return value
		case *atomic.Pointer[LogTraceContext]:
			if current := value.Load(); current != nil {
				return *current
			}
		}
	}
	return LogTraceContext{}
}

type loggingTestWriter struct {
	writes atomic.Int64
	closed atomic.Bool
}

func (w *loggingTestWriter) Write(data []byte) (int, error) {
	w.writes.Add(1)
	return len(data), nil
}

func (w *loggingTestWriter) Close() error {
	w.closed.Store(true)
	return nil
}

func TestStructuredLoggingEndpointIsolationAndClose(t *testing.T) {
	silentWriter := new(loggingTestWriter)
	silent := newEndpointTest(t, Config{Name: "silent-endpoint", Logging: LoggingConfig{Output: silentWriter}})
	t.Cleanup(func() { _ = silent.Close() })
	if silent.logger.Enabled(LogError) {
		t.Fatal("zero backend enabled logging")
	}
	first, second := new(loggingTestSink), new(loggingTestSink)
	firstBackend, secondBackend := &loggingTestBackend{sink: first}, &loggingTestBackend{sink: second}
	firstWriter, secondWriter := new(loggingTestWriter), new(loggingTestWriter)
	left := newEndpointTest(t, Config{
		Name: "left-endpoint", Logging: LoggingConfig{Backend: firstBackend, Output: firstWriter},
	})
	right := newEndpointTest(t, Config{
		Name: "right-endpoint", Logging: LoggingConfig{Backend: secondBackend, Output: secondWriter},
	})
	t.Cleanup(func() { _ = left.Close() })
	t.Cleanup(func() { _ = right.Close() })
	if err := left.Close(); err != nil {
		t.Fatal(err)
	}
	if err := left.Close(); err != nil {
		t.Fatal(err)
	}
	requireLifecycleLogging(t, first.snapshot(), "left-endpoint", "start", "close")
	requireLifecycleLogging(t, second.snapshot(), "right-endpoint", "start")
	if _, err := left.StartUDP(udpEndpointTestBind, UDPOptions{}); !errors.Is(err, ErrEndpointClosed) {
		t.Fatalf("closed endpoint UDP = %v", err)
	}
	requireLifecycleLogging(t, first.snapshot(), "left-endpoint", "start", "close")
	if err := right.Close(); err != nil {
		t.Fatal(err)
	}
	requireLifecycleLogging(t, second.snapshot(), "right-endpoint", "start", "close")
	if err := silent.Close(); err != nil {
		t.Fatal(err)
	}
	if silentWriter.writes.Load() != 0 || silentWriter.closed.Load() ||
		firstWriter.closed.Load() || secondWriter.closed.Load() ||
		firstBackend.calls.Load() != 1 || secondBackend.calls.Load() != 1 {
		t.Fatal("invalid writer or sink ownership after closure")
	}
}

func requireLifecycleLogging(t *testing.T, got []loggingTestRecord, endpoint string, operations ...string) {
	t.Helper()
	if len(got) != len(operations) {
		t.Fatalf("endpoint %s wrote %d records, want %d: %+v", endpoint, len(got), len(operations), got)
	}
	messages := map[string]string{"start": "endpoint started", "close": "endpoint closed"}
	for i, op := range operations {
		record := got[i]
		if record.level != LogInfo || record.message != messages[op] || record.text("endpoint") != endpoint ||
			record.text("operation") != op || record.text("component") != "endpoint" {
			t.Fatalf("endpoint %s record %d = %+v, want Info %s %s", endpoint, i, record, op, messages[op])
		}
	}
}

type blockingLoggingTestSink struct {
	loggingTestSink
	entered chan struct{}
	release chan struct{}
}

func (s *blockingLoggingTestSink) Log(level LogLevel, message string, fields ...LogField) {
	if message == "blocked diagnostic" {
		close(s.entered)
		<-s.release
	}
	s.loggingTestSink.Log(level, message, fields...)
}

func TestStructuredLoggingCloseQuiescesInFlightRecord(t *testing.T) {
	sink := &blockingLoggingTestSink{entered: make(chan struct{}), release: make(chan struct{})}
	e := newEndpointTest(t, Config{
		Name: "logging-drain", Logging: LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Output: io.Discard},
	})
	unblock := sync.OnceFunc(func() { close(sink.release) })
	t.Cleanup(func() {
		unblock()
		_ = e.Close()
	})
	exit := make(chan struct{})
	if err := e.RegisterExit(func(*Endpoint) { close(exit) }); err != nil {
		t.Fatal(err)
	}
	written := make(chan struct{})
	go func() {
		e.logger.Log(t.Context(), LogInfo, "fixture", "drain", "blocked diagnostic")
		close(written)
	}()
	endpointAwait(t, sink.entered)
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	endpointAwait(t, exit)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(endpointTestWait)
	defer deadline.Stop()
	for e.logger.Enabled(LogInfo) {
		select {
		case err := <-closed:
			t.Fatalf("Close returned with writer still blocked: %v", err)
		case <-deadline.C:
			t.Fatal("Close did not stop log admission")
		case <-ticker.C:
		}
	}
	e.logger.Log(t.Context(), LogInfo, "fixture", "drain", "late diagnostic")
	unblock()
	endpointAwait(t, written)
	if err := endpointAwait(t, closed); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, record := range sink.snapshot() {
		got = append(got, record.message)
	}
	if want := []string{"endpoint started", "blocked diagnostic", "endpoint closed"}; !slices.Equal(got, want) {
		t.Fatalf("shutdown logging order = %q, want %q", got, want)
	}
}

const (
	loggingParentTraceID = "00112233445566778899aabbccddeeff"
	loggingParentSpanID  = "0102030405060708"
	loggingChildSpanID   = "abcdef0405060708"
)

func TestStructuredLoggingFiltersBeforeTraceExtractionAndValidatesTrace(t *testing.T) {
	sink := new(loggingTestSink)
	backend := &loggingTestBackend{sink: sink}
	e := newEndpointTest(t, Config{
		Name: "trace-endpoint", Logging: LoggingConfig{Backend: backend, Output: io.Discard, Level: LogWarn},
	})
	t.Cleanup(func() { _ = e.Close() })
	parentTrace := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingParentSpanID, TraceFlags: "00", Valid: true}
	childTrace := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingChildSpanID, TraceFlags: "01", Valid: true}
	parent := context.WithValue(t.Context(), loggingTestTraceKey{}, parentTrace)
	child := context.WithValue(parent, loggingTestTraceKey{}, childTrace)
	e.logger.Log(child, LogDebug, "fixture", "filter", "debug filtered")
	e.logger.Log(child, LogInfo, "fixture", "filter", "info filtered")
	if backend.extractions.Load() != 0 || len(sink.snapshot()) != 0 {
		t.Fatal("filtered calls extracted a trace or reached the sink")
	}
	e.logger.Log(parent, LogWarn, "fixture", "current", "parent span", LogBool("retry", true))
	e.logger.Log(child, LogError, "fixture", "current", "child span", LogUint64("attempt", 73))
	records := sink.snapshot()
	if len(records) != 2 || records[0].level != LogWarn || records[1].level != LogError {
		t.Fatalf("enabled records = %+v", records)
	}
	requireLoggingTrace(t, records[0], parentTrace)
	requireLoggingTrace(t, records[1], childTrace)
	if backend.extractions.Load() != 2 {
		t.Fatalf("extracted %d contexts from two enabled synchronous calls", backend.extractions.Load())
	}

	for _, bad := range []LogTraceContext{
		{},
		{TraceID: loggingParentTraceID, SpanID: loggingParentSpanID, TraceFlags: "01"},
		{TraceID: strings.Repeat("0", 32), SpanID: loggingParentSpanID, TraceFlags: "01", Valid: true},
		{TraceID: loggingParentTraceID, SpanID: strings.Repeat("0", 16), TraceFlags: "01", Valid: true},
		{TraceID: loggingParentTraceID, SpanID: loggingParentSpanID, TraceFlags: "G1", Valid: true},
		{TraceID: loggingParentTraceID[:31], SpanID: loggingParentSpanID, TraceFlags: "01", Valid: true},
		{TraceID: loggingParentTraceID, SpanID: loggingParentSpanID[:15], TraceFlags: "01", Valid: true},
	} {
		e.logger.Log(context.WithValue(child, loggingTestTraceKey{}, bad), LogWarn,
			"fixture", "invalid", "invalid trace")
		record := sink.snapshot()
		requireLoggingTrace(t, record[len(record)-1], LogTraceContext{})
	}
}

func requireLoggingTrace(t *testing.T, record loggingTestRecord, want LogTraceContext) {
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

type discardLoggingSink struct{}

func (discardLoggingSink) Enabled(LogLevel) bool             { return true }
func (discardLoggingSink) Log(LogLevel, string, ...LogField) {}

func BenchmarkStructuredLoggingPaths(b *testing.B) {
	for _, mode := range []struct {
		name  string
		level LogLevel
		on    bool
	}{
		{"disabled", LogInfo, false},
		{"filtered-debug", LogInfo, true},
		{"enabled-debug", LogDebug, true},
	} {
		b.Run(mode.name, func(b *testing.B) {
			cfg := Config{Name: "benchmark-logging"}
			if mode.on {
				cfg.Logging = LoggingConfig{
					Backend: &loggingTestBackend{sink: discardLoggingSink{}}, Output: io.Discard, Level: mode.level,
				}
			}
			e, err := NewEndpoint(cfg)
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = e.Close() })
			ctx := b.Context()
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				if e.logger.Enabled(LogDebug) {
					e.logger.Log(ctx, LogDebug, "fixture", "progress", "operation progress", LogInt64("iteration", int64(i)))
				}
			}
		})
	}
}
