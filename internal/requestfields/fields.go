// Package requestfields validates counted fields and identifiers used in SIP requests.
package requestfields

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/sipforge/sipforge-go/sip"
)

// ErrInvalidHeader classifies a missing, ambiguous or invalid request header.
var ErrInvalidHeader = errors.New("invalid SIP request header")

// InputHeader selects a typed or textual request header and validates its address.
func InputHeader(name string, kind sip.HeaderType, header sip.Header, text []byte, required bool, uriField sip.SIPURIProtocolField) (sip.Header, error) {
	if header.Type() != sip.HeaderInvalid {
		if text != nil {
			return sip.Header{}, HeaderError(name, errors.New("supply one header representation"))
		}
		if header.Type() != kind {
			return sip.Header{}, HeaderError(name, errors.New("wrong typed SIP header"))
		}
	} else if text == nil {
		if required {
			return sip.Header{}, HeaderError(name, errors.New("missing required header"))
		}
		return sip.Header{}, nil
	} else {
		parsed, err := Parse([]byte(name), text)
		if err != nil {
			return sip.Header{}, HeaderError(name, err)
		}
		header = parsed
	}
	if err := ValidateAddress(header, uriField); err != nil {
		return sip.Header{}, HeaderError(name, err)
	}
	return header, nil
}

// ValidateAddress validates a typed address in its protocol field.
func ValidateAddress(header sip.Header, uriField sip.SIPURIProtocolField) error {
	address, ok := header.Address()
	if !ok || address.Wildcard() {
		return nil
	}
	if err := ValidateParameters(address.Parameters()); err != nil {
		return err
	}
	// The URI writer validates the selected protocol profile before examining
	// destination capacity. Preparation only needs that validation.
	_, err := address.URI().WriteToBuffer(nil, sip.SIPURIWriteOptions{ProtocolField: uriField})
	if errors.Is(err, io.ErrShortBuffer) {
		return nil
	}
	return err
}

// ValidateParameters rejects repeated address field parameters.
func ValidateParameters(parameters []sip.HeaderParameter) error {
	if len(parameters) < 2 {
		return nil
	}
	names := make(map[string]struct{}, len(parameters))
	for _, parameter := range parameters {
		name := strings.ToLower(string(parameter.Name))
		if _, duplicate := names[name]; duplicate {
			return errors.New("repeated SIP field parameter")
		}
		names[name] = struct{}{}
	}
	return nil
}

// HeaderError classifies a request header validation failure.
func HeaderError(name string, cause error) error {
	return fmt.Errorf("%w: %s: %w", ErrInvalidHeader, name, cause)
}

// Parse parses an exact SIP header value.
func Parse(name, value []byte) (sip.Header, error) {
	if bytes.ContainsAny(value, "\r\n") {
		return sip.Header{}, errors.New("SIP header value contains a line break")
	}
	header, consumed, err := sip.ParseHeaderValue(name, value)
	if err != nil {
		return sip.Header{}, err
	}
	if consumed != len(value) {
		return sip.Header{}, errors.New("SIP header value was not fully consumed")
	}
	return header, nil
}

// AppendAddressTag adds a tag to a From or To without one.
func AppendAddressTag(header sip.Header, tag []byte) (sip.Header, error) {
	if header.Type() != sip.HeaderFrom && header.Type() != sip.HeaderTo {
		return sip.Header{}, errors.New("SIP address tag requires From or To")
	}
	address, ok := header.Address()
	if !ok {
		return sip.Header{}, errors.New("missing typed SIP address")
	}
	if _, present := address.Tag(); present {
		return header, nil
	}
	const prefix = ";tag="
	old := header.Value()
	if len(old) > math.MaxInt-len(prefix)-len(tag) {
		return sip.Header{}, errors.New("tagged SIP address is too large")
	}
	value := make([]byte, 0, len(old)+len(prefix)+len(tag))
	value = append(value, old...)
	value = append(value, prefix...)
	value = append(value, tag...)
	return Parse(header.WireName(), value)
}

// NewIdentifier returns an independently owned random SIP token.
func NewIdentifier() []byte {
	var entropy [16]byte
	// On Go 1.25, Read fills the buffer and never returns an error.
	_, _ = rand.Read(entropy[:])
	return hex.AppendEncode(nil, entropy[:])
}
