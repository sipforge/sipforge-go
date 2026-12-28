package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
)

// Config selects the backend, output and minimum severity for an endpoint.
// A nil Backend disables logging. Output is required for an enabled backend.
// The caller owns Output and any buffering, rotation or flushing it requires.
type Config struct {
	Backend Backend
	Level   Level
	Output  io.Writer
}

// Backend constructs an endpoint-local sink and snapshots trace context.
// TraceContext may be called concurrently. It must return without retaining
// the supplied context or application state derived from it. Its callbacks
// must not wait for shutdown.
type Backend interface {
	NewLoggingSink(Config) (Sink, error)
	TraceContext(context.Context) TraceContext
}

// TraceContext contains the neutral identifiers for a valid span. IDs are
// lowercase hexadecimal with 32 digits for the trace and 16 for the span.
// TraceFlags has two lowercase hexadecimal digits. Invalid values are omitted.
type TraceContext struct {
	TraceID, SpanID, TraceFlags string
	Valid                       bool
}

// Sink observes synchronous, endpoint-local events. Its methods may be
// called concurrently and must return without panicking. Callbacks and
// writers must not wait for shutdown or recursively use the same sink.
// Log treats fields as read-only for the call. A sink must handle writer
// failures without further output or changes to the observed operation.
type Sink interface {
	Enabled(Level) bool
	Log(Level, string, ...Field)
}

// Logger is a concurrency-safe endpoint facade. Its zero value is silent.
// Copies share their endpoint's configuration and finish together.
type Logger struct {
	state *loggerState
}

type loggerState struct {
	endpoint string
	level    Level
	backend  Backend
	sink     Sink

	mu      sync.Mutex
	stopped atomic.Bool
	active  sync.WaitGroup
}

// New validates cfg and initializes its sink before the endpoint starts work.
func New(endpoint string, cfg Config) (Logger, error) {
	if cfg.Level.String() == "" {
		return Logger{}, fmt.Errorf("invalid log level %d", cfg.Level)
	}
	if cfg.Backend == nil {
		return Logger{}, nil
	}
	if nilValue(cfg.Backend) {
		return Logger{}, errors.New("invalid nil logging backend")
	}
	if nilValue(cfg.Output) {
		return Logger{}, errors.New("logging requires an output writer")
	}
	sink, err := cfg.Backend.NewLoggingSink(cfg)
	if err != nil {
		return Logger{}, fmt.Errorf("construct logging sink: %w", err)
	}
	if nilValue(sink) {
		return Logger{}, errors.New("logging backend returned a nil sink")
	}
	return Logger{state: &loggerState{endpoint: endpoint, level: cfg.Level, backend: cfg.Backend, sink: sink}}, nil
}

// nilValue detects nil adapters and writers held in non-nil interface values.
func nilValue(value any) bool {
	switch reflected := reflect.ValueOf(value); reflected.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflected.IsNil()
	default:
		return false
	}
}

// Enabled reports whether level is eligible for logging. Call it before
// constructing fields that would allocate or do work for a filtered event.
func (l Logger) Enabled(level Level) bool {
	s := l.state
	if s == nil || !s.accepts(level) || !s.begin() {
		return false
	}
	defer s.active.Done()
	return s.sink.Enabled(level)
}

// Permits reports whether the endpoint's level admits level. It does not
// call the backend, so a state owner can use it when recording a transition
// to be logged after releasing the state lane.
func (l Logger) Permits(level Level) bool {
	s := l.state
	return s != nil && !s.stopped.Load() && s.accepts(level)
}

func (s *loggerState) accepts(level Level) bool {
	return level >= s.level && level.String() != ""
}

// Capture returns an independent trace snapshot for asynchronous work.
// Callers should first check whether an eventual event is eligible for logging.
func (l Logger) Capture(ctx context.Context) TraceContext {
	s := l.state
	if s == nil || ctx == nil || !s.begin() {
		return TraceContext{}
	}
	defer s.active.Done()
	trace := s.trace(ctx)
	trace.TraceID = strings.Clone(trace.TraceID)
	trace.SpanID = strings.Clone(trace.SpanID)
	trace.TraceFlags = strings.Clone(trace.TraceFlags)
	return trace
}

func (s *loggerState) trace(ctx context.Context) TraceContext {
	if ctx != nil {
		if captured := CapturedTrace(ctx); captured.Valid {
			return captured
		}
		if trace := s.backend.TraceContext(ctx); trace.valid() {
			return trace
		}
	}
	return TraceContext{}
}

type capturedTraceKey struct{}

// CapturedTrace returns an existing neutral trace snapshot without consulting
// a backend or synthesizing a span.
func CapturedTrace(ctx context.Context) TraceContext {
	if ctx != nil {
		if trace, ok := ctx.Value(capturedTraceKey{}).(TraceContext); ok && trace.valid() {
			return trace
		}
	}
	return TraceContext{}
}

// WithCapturedTrace associates an immutable trace snapshot with a new
// operation context. It does not retain the context from which it was read.
func WithCapturedTrace(ctx context.Context, trace TraceContext) context.Context {
	if !trace.valid() {
		return ctx
	}
	return context.WithValue(ctx, capturedTraceKey{}, trace)
}

// Log emits an event with the current span from ctx. A nil ctx omits tracing.
func (l Logger) Log(ctx context.Context, level Level, component, operation, msg string, fields ...Field) {
	s := l.state
	if s == nil || !s.accepts(level) || !s.begin() {
		return
	}
	defer s.active.Done()
	if s.sink.Enabled(level) {
		s.emit(s.trace(ctx), level, component, operation, msg, fields, nil)
	}
}

// LogUntraced emits an event without consulting the backend for trace context.
func (l Logger) LogUntraced(level Level, component, operation, msg string, fields ...Field) {
	l.LogCaptured(TraceContext{}, level, component, operation, msg, fields...)
}

// LogCaptured emits an event with identifiers captured during admission.
func (l Logger) LogCaptured(trace TraceContext, level Level, component, operation, msg string, fields ...Field) {
	l.logCaptured(trace, level, component, operation, msg, fields, nil)
}

func (l Logger) logCaptured(trace TraceContext, level Level, component, operation, msg string, fields []Field, buildFields func([]Field) []Field) {
	s := l.state
	if s == nil || !s.accepts(level) || !s.begin() {
		return
	}
	defer s.active.Done()
	if s.sink.Enabled(level) {
		if !trace.valid() {
			trace = TraceContext{}
		}
		s.emit(trace, level, component, operation, msg, fields, buildFields)
	}
}

func (s *loggerState) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped.Load() {
		return false
	}
	s.active.Add(1)
	return true
}

func (s *loggerState) emit(trace TraceContext, level Level, component, operation, msg string, fields []Field, buildFields func([]Field) []Field) {
	var buffer [8]Field
	all := buffer[:0]
	if s.endpoint != "" {
		all = append(all, String("endpoint", s.endpoint))
	}
	if component != "" {
		all = append(all, String("component", component))
	}
	if operation != "" {
		all = append(all, String("operation", operation))
	}
	if trace.Valid {
		all = append(all, String("trace_id", trace.TraceID), String("span_id", trace.SpanID), String("trace_flags", trace.TraceFlags))
	}
	all = append(all, fields...)
	if buildFields != nil {
		all = buildFields(all)
	}
	s.sink.Log(level, msg, all...)
}

// Finish stops admission and waits for active callbacks before the last event.
// The endpoint's single shutdown owner calls Finish outside its state locks.
func (l Logger) Finish(level Level, component, operation, msg string, fields ...Field) {
	s := l.state
	if s == nil {
		return
	}
	s.mu.Lock()
	stopped := s.stopped.Swap(true)
	s.mu.Unlock()
	if stopped {
		return
	}
	s.active.Wait()
	if s.accepts(level) && s.sink.Enabled(level) {
		s.emit(TraceContext{}, level, component, operation, msg, fields, nil)
	}
}

func (trace TraceContext) valid() bool {
	return trace.Valid &&
		validHex(trace.TraceID, 32, true) &&
		validHex(trace.SpanID, 16, true) &&
		validHex(trace.TraceFlags, 2, false)
}

func validHex(value string, length int, nonzero bool) bool {
	if len(value) != length {
		return false
	}
	var containsNonzero bool
	for i := range len(value) {
		digit := value[i]
		if (digit < '0' || digit > '9') && (digit < 'a' || digit > 'f') {
			return false
		}
		containsNonzero = containsNonzero || digit != '0'
	}
	return !nonzero || containsNonzero
}
