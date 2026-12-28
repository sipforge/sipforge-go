// Package requestline constructs checked SIP request lines for signaling services.
package requestline

import (
	"errors"
	"fmt"

	"github.com/sipforge/sipforge-go/sip"
)

// ErrTarget classifies a missing, ambiguous or invalid Request-URI.
var ErrTarget = errors.New("invalid SIP request target")

// New constructs a SIP request using one typed or textual target representation.
func New(method sip.Method, target *sip.URI, text []byte) (*sip.Message, error) {
	// Validate the method separately so a constructor failure after this point
	// can be classified as a Request-URI failure.
	if _, err := sip.BorrowMethod(method.Token()); err != nil {
		return nil, err
	}
	if text != nil {
		if target != nil {
			return nil, fmt.Errorf("%w: supply one target representation", ErrTarget)
		}
		var err error
		target, err = sip.ParseURI(text, sip.URIParseOptions{})
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrTarget, err)
		}
	}
	msg, err := sip.NewRequest(method, target)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTarget, err)
	}
	return msg, nil
}
