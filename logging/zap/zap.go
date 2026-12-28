// Package zap provides an opt-in JSON logging backend for SipForge using Zap.
package zap

import (
	"context"
	"errors"
	"time"

	"github.com/sipforge/sipforge-go"
	"go.opentelemetry.io/otel/trace"
	uberzap "go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type backend struct{}

// Backend returns a Zap implementation of the SipForge logging backend.
// Output remains owned by the caller and each sink serializes its writes.
func Backend() sipforge.LoggingBackend { return backend{} }

func (backend) NewLoggingSink(config sipforge.LoggingConfig) (sipforge.LoggingSink, error) {
	minimum, ok := zapLevel(config.Level)
	if !ok {
		return nil, errors.New("invalid Zap logging level")
	}
	if config.Output == nil {
		return nil, errors.New("missing Zap logging output")
	}
	encoder := zapcore.NewJSONEncoder(zapcore.EncoderConfig{
		MessageKey:  "msg",
		LevelKey:    "level",
		TimeKey:     "time",
		EncodeLevel: zapcore.LowercaseLevelEncoder,
		EncodeTime:  zapcore.RFC3339NanoTimeEncoder,
	})
	output := zapcore.Lock(zapcore.AddSync(config.Output))
	return &sink{core: zapcore.NewCore(encoder, output, minimum)}, nil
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

type sink struct{ core zapcore.Core }

func (s *sink) Enabled(level sipforge.LogLevel) bool {
	mapped, ok := zapLevel(level)
	return ok && s.core.Enabled(mapped)
}

func (s *sink) Log(level sipforge.LogLevel, message string, fields ...sipforge.LogField) {
	mapped, ok := zapLevel(level)
	if !ok || !s.core.Enabled(mapped) {
		return
	}
	var inline [8]zapcore.Field
	values := inline[:0]
	for _, field := range fields {
		key := field.Key()
		switch field.Kind() {
		case sipforge.LogStringField, sipforge.LogErrorField:
			values = append(values, uberzap.String(key, field.StringValue()))
		case sipforge.LogBoolField:
			values = append(values, uberzap.Bool(key, field.BoolValue()))
		case sipforge.LogInt64Field:
			values = append(values, uberzap.Int64(key, field.Int64Value()))
		case sipforge.LogUint64Field:
			values = append(values, uberzap.Uint64(key, field.Uint64Value()))
		case sipforge.LogDurationField:
			values = append(values, uberzap.Int64(key, field.DurationValue().Nanoseconds()))
		}
	}
	// Writing to the core directly keeps output failures observational.
	_ = s.core.Write(zapcore.Entry{Time: time.Now().UTC(), Level: mapped, Message: message}, values)
}

func zapLevel(level sipforge.LogLevel) (zapcore.Level, bool) {
	switch level {
	case sipforge.LogDebug:
		return zapcore.DebugLevel, true
	case sipforge.LogInfo:
		return zapcore.InfoLevel, true
	case sipforge.LogWarn:
		return zapcore.WarnLevel, true
	case sipforge.LogError:
		return zapcore.ErrorLevel, true
	default:
		return 0, false
	}
}
