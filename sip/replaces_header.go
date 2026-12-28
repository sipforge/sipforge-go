package sip

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

// ReplacesValue identifies the dialog selected by a Replaces field. ToTag
// identifies the recipient's local tag and FromTag identifies its remote
// tag. Parameters holds only extension parameters in their original order.
type ReplacesValue struct {
	CallID, ToTag, FromTag []byte
	EarlyOnly              bool
	Parameters             []HeaderParameter
}

// ParseReplaces parses one complete Replaces field value without its name or
// line terminator. It returns independent copies of the identifiers and the
// extension parameters. Parse the enclosing SIP message first for folded rows.
func ParseReplaces(src []byte) (ReplacesValue, error) {
	if !validMessageHeaderValue(src) {
		return ReplacesValue{}, errors.New("invalid SIP Replaces field value")
	}
	callID := src
	var parameterBytes []byte
	if start := bytes.IndexByte(src, ';'); start >= 0 {
		callID, parameterBytes = src[:start], src[start:]
	}
	callID = bytes.Trim(callID, " \t")
	if err := validateRoutingCallID(callID); err != nil {
		return ReplacesValue{}, err
	}
	parameters, err := ParseHeaderParameters(parameterBytes)
	if err != nil {
		return ReplacesValue{}, fmt.Errorf("invalid SIP Replaces parameters: %w", err)
	}
	var value ReplacesValue
	for _, parameter := range parameters {
		switch kind := replacesParameter(parameter.Name); kind {
		case replacesToTag, replacesFromTag:
			if !parameter.HasValue || !validMessageToken(parameter.Value) {
				return ReplacesValue{}, errors.New("SIP Replaces tag must be a token")
			}
			if kind == replacesToTag {
				value.ToTag = parameter.Value
			} else {
				value.FromTag = parameter.Value
			}
		case replacesEarlyOnly:
			if parameter.HasValue {
				return ReplacesValue{}, errors.New("SIP Replaces early-only must be a flag")
			}
			value.EarlyOnly = true
		default:
			value.Parameters = append(value.Parameters, parameter)
		}
	}
	if value.ToTag == nil || value.FromTag == nil {
		return ReplacesValue{}, errors.New("SIP Replaces requires one to-tag and one from-tag")
	}
	value.CallID = bytes.Clone(callID)
	return value, nil
}

// NewReplacesHeader constructs an independent Replaces field. Tag values must
// be tokens. Extension values use their wire spelling, including any quotes.
func NewReplacesHeader(value ReplacesValue) (Header, error) {
	if err := validateRoutingCallID(value.CallID); err != nil {
		return Header{}, err
	}
	if !validMessageToken(value.ToTag) || !validMessageToken(value.FromTag) {
		return Header{}, errors.New("SIP Replaces requires two token tags")
	}
	wire := append(bytes.Clone(value.CallID), ";to-tag="...)
	wire = append(wire, value.ToTag...)
	wire = append(wire, ";from-tag="...)
	wire = append(wire, value.FromTag...)
	if value.EarlyOnly {
		wire = append(wire, ";early-only"...)
	}
	for _, parameter := range value.Parameters {
		if !validMessageToken(parameter.Name) || replacesParameter(parameter.Name) != replacesExtension {
			return Header{}, errors.New("invalid SIP Replaces extension parameter name")
		}
		wire = append(wire, ';')
		wire = append(wire, parameter.Name...)
		if parameter.HasValue {
			wire = append(wire, '=')
			wire = append(wire, parameter.Value...)
		}
	}
	decoded, err := ParseReplaces(wire)
	if err != nil {
		return Header{}, err
	}
	if !slices.EqualFunc(decoded.Parameters, value.Parameters, func(a, b HeaderParameter) bool {
		return a.HasValue == b.HasValue && bytes.Equal(a.Name, b.Name) && bytes.Equal(a.Value, b.Value)
	}) {
		return Header{}, errors.New("invalid SIP Replaces extension parameter value")
	}
	return newGenericHeaderWithOwnedValue([]byte("Replaces"), wire)
}

// Replaces projects a Replaces row as an independently owned value. The
// second result reports whether the row has that name and a valid value.
func (h Header) Replaces() (ReplacesValue, bool) {
	if text.CompareFold(h.WireName(), []byte("Replaces")) != 0 {
		return ReplacesValue{}, false
	}
	value, err := ParseReplaces(h.Value())
	return value, err == nil
}

type replacesParameterKind uint8

const (
	replacesExtension replacesParameterKind = iota
	replacesToTag
	replacesFromTag
	replacesEarlyOnly
)

func replacesParameter(name []byte) replacesParameterKind {
	switch {
	case text.CompareFold(name, []byte("to-tag")) == 0:
		return replacesToTag
	case text.CompareFold(name, []byte("from-tag")) == 0:
		return replacesFromTag
	case text.CompareFold(name, []byte("early-only")) == 0:
		return replacesEarlyOnly
	default:
		return replacesExtension
	}
}
