package siprec

import (
	"errors"
	"fmt"
	"slices"

	"github.com/pion/sdp/v3"
)

// ErrInvalidDescription identifies an SDP document that violates the recording profile.
var ErrInvalidDescription = errors.New("invalid recording session description")

// MediaLabels maps each media-level label to its zero-based section index.
// Sections without a label are omitted. An invalid or ambiguous label
// returns an error. The map is independent of the description.
func MediaLabels(description *sdp.SessionDescription) (map[string]int, error) {
	if description == nil {
		return nil, ErrInvalidDescription
	}
	labels := make(map[string]int)
	for i, medium := range description.MediaDescriptions {
		if medium == nil {
			return nil, DescriptionError(i, "missing media section")
		}
		var found bool
		for _, attribute := range medium.Attributes {
			if attribute.Key != "label" {
				continue
			}
			_, duplicate := labels[attribute.Value]
			if found || duplicate || !validLabel(attribute.Value) {
				return nil, DescriptionError(i, "invalid or ambiguous label")
			}
			labels[attribute.Value] = i
			found = true
		}
	}
	return labels, nil
}

func validLabel(label string) bool {
	if label == "" {
		return false
	}
	for i := range len(label) {
		b := label[i]
		if 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' {
			continue
		}
		switch b {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '{', '|', '}', '~':
		default:
			return false
		}
	}
	return true
}

func CheckOfferLabels(offer *sdp.SessionDescription, includeRemoved bool) error {
	labels, err := MediaLabels(offer)
	if err != nil {
		return err
	}
	for i, medium := range offer.MediaDescriptions {
		if medium.MediaName.Port.Value == 0 && !includeRemoved {
			continue
		}
		value, _ := medium.Attribute("label")
		if index, exists := labels[value]; !exists || index != i {
			return DescriptionError(i, "missing recording label")
		}
	}
	return nil
}

// ValidateSRSAnswer checks ordered media positions and receive directions for
// an SRS answer to an SRC offer. The native session also validates
// the media layout and timing. No label echo is required.
func ValidateSRSAnswer(offer, answer *sdp.SessionDescription) error {
	if offer == nil || answer == nil || len(offer.MediaDescriptions) != len(answer.MediaDescriptions) {
		return ErrInvalidDescription
	}
	offerDirection, offerOK := directionAttribute(offer.Attributes)
	answerDirection, answerOK := directionAttribute(answer.Attributes)
	if !offerOK || !answerOK {
		return ErrInvalidDescription
	}
	for i, offered := range offer.MediaDescriptions {
		resolved := answer.MediaDescriptions[i]
		if !SameMediaPosition(offered, resolved) {
			return DescriptionError(i, "answer changed media position")
		}
		send, sendOK := mediaDirection(offerDirection, offered)
		receive, receiveOK := mediaDirection(answerDirection, resolved)
		if !sendOK || !receiveOK {
			return DescriptionError(i, "invalid media direction attributes")
		}
		if resolved.MediaName.Port.Value == 0 {
			continue
		}
		if offered.MediaName.Port.Value == 0 {
			return DescriptionError(i, "answer activated a rejected stream")
		}
		if receive != "inactive" && (receive != "recvonly" || send != "sendonly" && send != "sendrecv") {
			return DescriptionError(i, "invalid recording answer direction")
		}
	}
	return nil
}

func SameMediaPosition(first, second *sdp.MediaDescription) bool {
	return first != nil && second != nil && first.MediaName.Media == second.MediaName.Media &&
		slices.Equal(first.MediaName.Protos, second.MediaName.Protos)
}

// CheckOfferPositions verifies which existing stream positions can be
// changed in a new offer. Label admission is a separate policy.
func CheckOfferPositions(role Role, previous, offer *sdp.SessionDescription) error {
	if !role.Valid() || previous == nil || offer == nil {
		return ErrInvalidDescription
	}
	old, next := previous.MediaDescriptions, offer.MediaDescriptions
	if len(next) < len(old) || role == SRS && len(next) != len(old) {
		return ErrInvalidDescription
	}
	for i, medium := range old {
		if !SameMediaPosition(medium, next[i]) {
			if role != SRC || medium == nil || next[i] == nil || medium.MediaName.Port.Value != 0 {
				return DescriptionError(i, "offer changed an existing media position")
			}
		}
		if role == SRS && medium.MediaName.Port.Value == 0 && next[i].MediaName.Port.Value != 0 {
			return DescriptionError(i, "SRS offer activated a removed stream")
		}
	}
	return nil
}

func mediaDirection(session string, medium *sdp.MediaDescription) (string, bool) {
	media, mediaOK := directionAttribute(medium.Attributes)
	if !mediaOK {
		return "", false
	}
	if media != "" {
		return media, true
	}
	if session != "" {
		return session, true
	}
	return "sendrecv", true
}

func directionAttribute(attributes []sdp.Attribute) (string, bool) {
	var direction string
	for _, attribute := range attributes {
		switch attribute.Key {
		case "sendonly", "recvonly", "sendrecv", "inactive":
			if direction != "" || attribute.Value != "" {
				return "", false
			}
			direction = attribute.Key
		}
	}
	return direction, true
}

func DescriptionError(index int, reason string) error {
	return fmt.Errorf("%w: media section %d: %s", ErrInvalidDescription, index+1, reason)
}
