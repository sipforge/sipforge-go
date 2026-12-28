package sipforge

import (
	"time"

	"github.com/sipforge/sipforge-go/endpoint"
)

// LogLevel is the severity of a structured diagnostic event.
type LogLevel = endpoint.LogLevel

// LogDebug describes detailed protocol or service progress.
const LogDebug = endpoint.LogDebug

// LogInfo describes low-frequency lifecycle events.
const LogInfo = endpoint.LogInfo

// LogWarn describes recoverable failures, overload or security refusals.
const LogWarn = endpoint.LogWarn

// LogError describes terminal local failures.
const LogError = endpoint.LogError

// LoggingConfig selects an endpoint-local sink, minimum severity and output.
// A nil Backend disables logging. The caller retains ownership of Output.
type LoggingConfig = endpoint.LoggingConfig

// LoggingBackend constructs a sink and snapshots trace correlation for it.
type LoggingBackend = endpoint.LoggingBackend

// LoggingSink accepts structured events through concurrency-safe callbacks.
// Callbacks must return for the owning operation to finish. They must not
// wait for shutdown or recursively use the same sink.
type LoggingSink = endpoint.LoggingSink

// LogTraceContext is a backend-neutral trace identifier snapshot.
type LogTraceContext = endpoint.LogTraceContext

// LogFieldKind identifies the typed value of a structured log field.
type LogFieldKind = endpoint.LogFieldKind

// LogStringField has a string value.
const LogStringField = endpoint.LogStringField

// LogBoolField has a boolean value.
const LogBoolField = endpoint.LogBoolField

// LogInt64Field has a signed integer value.
const LogInt64Field = endpoint.LogInt64Field

// LogUint64Field has an unsigned integer value.
const LogUint64Field = endpoint.LogUint64Field

// LogDurationField has a duration value.
const LogDurationField = endpoint.LogDurationField

// LogErrorField has a stable error category accessible through StringValue.
const LogErrorField = endpoint.LogErrorField

// LogField is an immutable typed diagnostic attribute. Its zero value
// represents no field. Call Kind to select the corresponding value accessor.
type LogField = endpoint.LogField

// LogString returns an attribute containing value.
func LogString(key, value string) LogField { return endpoint.LogString(key, value) }

// LogBool returns an attribute containing value.
func LogBool(key string, value bool) LogField { return endpoint.LogBool(key, value) }

// LogInt64 returns an attribute containing value.
func LogInt64(key string, value int64) LogField { return endpoint.LogInt64(key, value) }

// LogUint64 returns an attribute containing value.
func LogUint64(key string, value uint64) LogField { return endpoint.LogUint64(key, value) }

// LogDuration returns an attribute containing value.
func LogDuration(key string, value time.Duration) LogField { return endpoint.LogDuration(key, value) }

// LogErrorCategory returns an attribute containing a stable error category.
func LogErrorCategory(key, category string) LogField { return endpoint.LogErrorCategory(key, category) }
