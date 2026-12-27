// Package logging provides endpoint-local, backend-neutral structured logging.
package logging

import "time"

// Level is the minimum severity of a structured event.
type Level int8

const (
	Debug Level = -4
	Info  Level = 0
	Warn  Level = 4
	Error Level = 8
)

// String returns the lowercase severity or an empty string for an invalid level.
func (level Level) String() string {
	switch level {
	case Debug:
		return "debug"
	case Info:
		return "info"
	case Warn:
		return "warn"
	case Error:
		return "error"
	default:
		return ""
	}
}

// FieldKind identifies the value carried by a Field.
type FieldKind uint8

const (
	StringField FieldKind = iota + 1
	BoolField
	Int64Field
	Uint64Field
	DurationField
	ErrorField
)

// Field holds one immutable typed event attribute. Its zero value is invalid.
type Field struct {
	key  string
	kind FieldKind
	text string
	bits uint64
}

// Key returns the structured field name.
func (f Field) Key() string { return f.key }

// Kind identifies which accessor reads the field value.
func (f Field) Kind() FieldKind { return f.kind }

// StringValue returns the value of a string or classified error field.
func (f Field) StringValue() string { return f.text }

// BoolValue returns the value of a boolean field.
func (f Field) BoolValue() bool { return f.bits != 0 }

// Int64Value returns the value of a signed integer field.
func (f Field) Int64Value() int64 { return int64(f.bits) }

// Uint64Value returns the value of an unsigned integer field.
func (f Field) Uint64Value() uint64 { return f.bits }

// DurationValue returns the value of a duration field.
func (f Field) DurationValue() time.Duration { return time.Duration(f.bits) }

// String constructs a string field.
func String(key, value string) Field { return Field{key: key, kind: StringField, text: value} }

// Bool constructs a boolean field.
func Bool(key string, value bool) Field {
	field := Field{key: key, kind: BoolField}
	if value {
		field.bits = 1
	}
	return field
}

// Int64 constructs a signed integer field.
func Int64(key string, value int64) Field {
	return Field{key: key, kind: Int64Field, bits: uint64(value)}
}

// Uint64 constructs an unsigned integer field.
func Uint64(key string, value uint64) Field { return Field{key: key, kind: Uint64Field, bits: value} }

// Duration constructs a duration field.
func Duration(key string, value time.Duration) Field {
	return Field{key: key, kind: DurationField, bits: uint64(value)}
}

// ErrorCategory constructs a field for a classified, stable error value.
func ErrorCategory(key, category string) Field {
	return Field{key: key, kind: ErrorField, text: category}
}
