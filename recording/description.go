package recording

import (
	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go/internal/siprec"
)

// ErrInvalidDescription identifies an SDP document that violates the
// recording profile.
var ErrInvalidDescription = siprec.ErrInvalidDescription

// MediaLabels maps each media-level label to its zero-based section index.
// Sections without a label are omitted. An invalid or ambiguous label
// returns an error. The map is independent of the description.
func MediaLabels(description *sdp.SessionDescription) (map[string]int, error) {
	return siprec.MediaLabels(description)
}

// ValidateSRSAnswer checks ordered media positions and receive directions for
// an SRS answer to an SRC offer. No label echo is required.
func ValidateSRSAnswer(offer, answer *sdp.SessionDescription) error {
	return siprec.ValidateSRSAnswer(offer, answer)
}

// ValidateOfferChange checks retained media positions in a recording update.
// The SRS can remove established streams with port zero. SRC offers can add
// streams, resume a paused section and reuse a previously removed position.
func ValidateOfferChange(role Role, previous, offer *sdp.SessionDescription) error {
	if err := siprec.CheckOfferPositions(siprec.Role(role), previous, offer); err != nil {
		return err
	}
	if role == SRC {
		return siprec.CheckOfferLabels(offer, false)
	}
	return nil
}
