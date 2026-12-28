// Package zerolog provides an opt-in JSON logging backend for SipForge using Zerolog.
package zerolog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"time"

	rszerolog "github.com/rs/zerolog"
	"github.com/sipforge/sipforge-go"
	"go.opentelemetry.io/otel/trace"
)

type backend struct{}

// Backend returns a Zerolog implementation of the SipForge logging backend.
// Output remains owned by the caller and each sink serializes its writes.
func Backend() sipforge.LoggingBackend { return backend{} }

func (backend) NewLoggingSink(config sipforge.LoggingConfig) (sipforge.LoggingSink, error) {
	if levelName(config.Level) == "" {
		return nil, errors.New("invalid Zerolog logging level")
	}
	if config.Output == nil {
		return nil, errors.New("missing Zerolog logging output")
	}
	output := rszerolog.SyncWriter(config.Output)
	logger := rszerolog.New(observationalWriter{output: output})
	return &sink{logger: logger, output: output, minimum: config.Level}, nil
}

func (backend) TraceContext(ctx context.Context) sipforge.LogTraceContext {
	span := trace.SpanContextFromContext(ctx)
	if !span.IsValid() {
		return sipforge.LogTraceContext{}
	}
	return sipforge.LogTraceContext{
		TraceID:    span.TraceID().String(),
		SpanID:     span.SpanID().String(),
		TraceFlags: span.TraceFlags().String(),
		Valid:      true,
	}
}

type observationalWriter struct{ output io.Writer }

func (w observationalWriter) Write(data []byte) (int, error) {
	// Zerolog routes write errors to a global hook or stderr. The sink owns
	// observability here, so no writer failure escapes to those fallbacks.
	_, _ = w.output.Write(data)
	return len(data), nil
}

type sink struct {
	logger  rszerolog.Logger
	output  io.Writer
	minimum sipforge.LogLevel
}

func (s *sink) Enabled(level sipforge.LogLevel) bool {
	return level >= s.minimum && levelName(level) != ""
}

func (s *sink) Log(level sipforge.LogLevel, message string, fields ...sipforge.LogField) {
	name := levelName(level)
	if level < s.minimum || name == "" {
		return
	}
	// Use a level-free event and explicit keys to avoid Zerolog's global
	// severity, field name, duration and time formatting options.
	at := time.Now().UTC().Format(time.RFC3339Nano)
	event := s.logger.Log()
	if !event.Enabled() {
		// Zerolog's process-wide Disabled level can suppress even a level-free
		// event. Honor this endpoint's configuration on the same writer.
		s.writeJSON(at, name, message, fields)
		return
	}
	event.Str("time", at).
		Str("level", name).
		Str("msg", message)
	for _, field := range fields {
		key := field.Key()
		switch field.Kind() {
		case sipforge.LogStringField, sipforge.LogErrorField:
			event.Str(key, field.StringValue())
		case sipforge.LogBoolField:
			event.Bool(key, field.BoolValue())
		case sipforge.LogInt64Field:
			event.Int64(key, field.Int64Value())
		case sipforge.LogUint64Field:
			event.Uint64(key, field.Uint64Value())
		case sipforge.LogDurationField:
			event.Int64(key, field.DurationValue().Nanoseconds())
		}
	}
	event.Send()
}

func (s *sink) writeJSON(at, level, message string, fields []sipforge.LogField) {
	line := appendJSONString(appendJSONKey([]byte{'{'}, "time"), at)
	line = appendJSONString(appendJSONKey(line, "level"), level)
	line = appendJSONString(appendJSONKey(line, "msg"), message)
	for _, field := range fields {
		start := len(line)
		line = appendJSONKey(line, field.Key())
		switch field.Kind() {
		case sipforge.LogStringField, sipforge.LogErrorField:
			line = appendJSONString(line, field.StringValue())
		case sipforge.LogBoolField:
			line = strconv.AppendBool(line, field.BoolValue())
		case sipforge.LogInt64Field:
			line = strconv.AppendInt(line, field.Int64Value(), 10)
		case sipforge.LogUint64Field:
			line = strconv.AppendUint(line, field.Uint64Value(), 10)
		case sipforge.LogDurationField:
			line = strconv.AppendInt(line, field.DurationValue().Nanoseconds(), 10)
		default:
			line = line[:start]
		}
	}
	_, _ = s.output.Write(append(line, '}', '\n'))
}

func appendJSONKey(dst []byte, key string) []byte {
	if len(dst) > 1 {
		dst = append(dst, ',')
	}
	return append(appendJSONString(dst, key), ':')
}

func appendJSONString(dst []byte, value string) []byte {
	encoded, _ := json.Marshal(value)
	return append(dst, encoded...)
}

func levelName(level sipforge.LogLevel) string {
	switch level {
	case sipforge.LogDebug:
		return "debug"
	case sipforge.LogInfo:
		return "info"
	case sipforge.LogWarn:
		return "warn"
	case sipforge.LogError:
		return "error"
	default:
		return ""
	}
}
