package sip

import "errors"

// ParseErrorKind classifies a parse failure.
type ParseErrorKind uint8

const (
	ParseSyntax       ParseErrorKind = iota + 1 // Malformed wire syntax.
	ParseInvalidValue                           // Syntactically valid token outside its supported range.
)

// ParseSection identifies the region of a message that could not be parsed.
type ParseSection uint8

const (
	ParseEnvelope          ParseSection = iota // Envelope or header/body boundary.
	ParseRequestLine                           // Request start line.
	ParseStatusLineSection                     // Response start line.
	ParseHeader                                // Header row.
)

// ParseError describes a fatal parse error or recoverable header diagnostic.
// Line and Column are one-based when known and zero when unavailable.
// Header, when present, is an independently owned header name.
type ParseError struct {
	Kind         ParseErrorKind
	Section      ParseSection
	Line, Column int
	Header       string
	Cause        error
}

// Error returns a description of the parse failure.
func (e *ParseError) Error() string {
	if e.Cause == nil {
		return "invalid SIP message"
	}
	return e.Cause.Error()
}

// Unwrap returns the underlying parse failure.
func (e *ParseError) Unwrap() error { return e.Cause }

func (f messageParseFailure) public() *ParseError {
	kind := ParseSyntax
	if f.invalidValue {
		kind = ParseInvalidValue
	}
	return &ParseError{
		Kind: kind, Section: ParseSection(f.section),
		Line: f.line, Column: f.column, Header: string(f.header), Cause: f.cause,
	}
}

// CapacityErrorKind distinguishes failures in computing a wire capacity.
type CapacityErrorKind uint8

const (
	CapacitySizeUnavailable CapacityErrorKind = iota + 1 // No application size bound was provided.
	CapacityOverflow                                     // The needed capacity exceeds the range of int.
)

// CapacityError reports an unavailable or unrepresentable capacity.
type CapacityError struct{ Kind CapacityErrorKind }

// Error describes the capacity failure.
func (e *CapacityError) Error() string {
	switch e.Kind {
	case CapacitySizeUnavailable:
		return errMessageSizeUnavailable.Error()
	case CapacityOverflow:
		return errMessageSizeOverflow.Error()
	default:
		return "invalid SIP message capacity"
	}
}

func publicMessageCapacityError(err error) error {
	switch {
	case errors.Is(err, errMessageSizeOverflow):
		return &CapacityError{Kind: CapacityOverflow}
	case errors.Is(err, errMessageSizeUnavailable):
		return &CapacityError{Kind: CapacitySizeUnavailable}
	default:
		return err
	}
}
