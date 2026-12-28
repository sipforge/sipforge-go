package endpoint

import (
	"context"
	"time"

	"github.com/sipforge/sipforge-go/internal/logging"
)

// LogLevel is the severity of a structured diagnostic event.
type LogLevel = logging.Level

const (
	// LogDebug describes detailed protocol or service progress.
	LogDebug LogLevel = logging.Debug
	// LogInfo describes low-frequency lifecycle events.
	LogInfo LogLevel = logging.Info
	// LogWarn describes recoverable failures, overload or security refusals.
	LogWarn LogLevel = logging.Warn
	// LogError describes terminal local failures.
	LogError LogLevel = logging.Error
)

// LoggingConfig selects an endpoint-local sink, minimum severity and output.
// A nil Backend disables logging. The caller retains ownership of Output.
type LoggingConfig = logging.Config

// LoggingBackend constructs a sink and snapshots trace correlation for it.
type LoggingBackend = logging.Backend

// LoggingSink accepts structured events through concurrency-safe callbacks.
// Callbacks must return for the owning operation to finish. They must not
// wait for shutdown or recursively use the same sink.
type LoggingSink = logging.Sink

// LogTraceContext is a backend-neutral trace identifier snapshot.
type LogTraceContext = logging.TraceContext

// SnapshotLogTrace captures diagnostic correlation at an asynchronous
// admission boundary without retaining ctx. An unconfigured or closed
// endpoint returns a zero trace.
func (e *Endpoint) SnapshotLogTrace(ctx context.Context) LogTraceContext {
	if e == nil {
		return LogTraceContext{}
	}
	return e.captureTransactionTrace(ctx)
}

// LogFieldKind identifies the typed value of a structured log field.
type LogFieldKind = logging.FieldKind

const (
	// LogStringField has a string value.
	LogStringField LogFieldKind = logging.StringField
	// LogBoolField has a boolean value.
	LogBoolField LogFieldKind = logging.BoolField
	// LogInt64Field has a signed integer value.
	LogInt64Field LogFieldKind = logging.Int64Field
	// LogUint64Field has an unsigned integer value.
	LogUint64Field LogFieldKind = logging.Uint64Field
	// LogDurationField has a duration value.
	LogDurationField LogFieldKind = logging.DurationField
	// LogErrorField has a stable error category accessible through StringValue.
	LogErrorField LogFieldKind = logging.ErrorField
)

// LogField is an immutable typed diagnostic attribute. Its zero value
// represents no field. Call Kind to select the corresponding value accessor.
type LogField = logging.Field

// LogString returns an attribute containing value.
func LogString(key, value string) LogField { return logging.String(key, value) }

// LogBool returns an attribute containing value.
func LogBool(key string, value bool) LogField { return logging.Bool(key, value) }

// LogInt64 returns an attribute containing value.
func LogInt64(key string, value int64) LogField { return logging.Int64(key, value) }

// LogUint64 returns an attribute containing value.
func LogUint64(key string, value uint64) LogField { return logging.Uint64(key, value) }

// LogDuration returns an attribute containing value.
func LogDuration(key string, value time.Duration) LogField { return logging.Duration(key, value) }

// LogErrorCategory returns an error attribute with a stable category.
// The caller supplies the classification and keeps raw error text private.
func LogErrorCategory(key, category string) LogField { return logging.ErrorCategory(key, category) }
