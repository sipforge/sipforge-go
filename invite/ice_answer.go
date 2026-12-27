package invite

import (
	"fmt"
	"slices"
	"strings"

	"github.com/pion/sdp/v3"
)

// ICEExchangeSection contains the independently inspected offer and answer for
// one corresponding media section, in SDP media order.
type ICEExchangeSection struct {
	Offer  ICESection
	Answer ICESection
}

// Enabled reports whether both sides negotiated ICE for the section.
func (s ICEExchangeSection) Enabled() bool { return s.Offer.Enabled() && s.Answer.Enabled() }

// PrepareICEAnswer returns an independently owned answer with ICE attributes
// limited to corresponding sections that can negotiate ICE. Keep both inputs
// stable for the duration of the call. The caller supplies agent capabilities
// and candidates through the answer document.
func PrepareICEAnswer(offer, answer *sdp.SessionDescription) (*sdp.SessionDescription, error) {
	offered, err := inspectICEOffer(offer)
	if err != nil {
		return nil, err
	}
	if answer == nil {
		return nil, fmt.Errorf("%w: missing answer", ErrInvalidICE)
	}
	if err := validateICEAnswerAttributeBoundaries(answer); err != nil {
		return nil, err
	}
	prepared, err := cloneDescription(answer)
	if err != nil {
		return nil, err
	}
	if err := validateAnswerShape(offer, prepared); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidICE, err)
	}

	eligible := make([]bool, len(offered))
	eligibleCount := 0
	for i, medium := range prepared.MediaDescriptions {
		_, mismatch := medium.Attribute(iceMismatchAttribute)
		acceptsICE := offered[i].Enabled() && medium.MediaName.Port.Value != 0
		if acceptsICE && !mismatch {
			eligible[i] = true
			eligibleCount++
			continue
		}
		stripICEMedia(medium, acceptsICE)
	}
	if eligibleCount > 0 && eligibleCount < len(eligible) {
		defaults, err := inspectICECredentials(prepared.Attributes)
		if err != nil {
			return nil, fmt.Errorf("session ICE credentials: %w", err)
		}
		for i, medium := range prepared.MediaDescriptions {
			if eligible[i] {
				inheritICEAnswerCredentials(medium, defaults)
			}
		}
		prepared.Attributes = slices.DeleteFunc(prepared.Attributes, func(a sdp.Attribute) bool {
			return a.Key == iceUfragAttribute || a.Key == icePasswordAttribute
		})
	}
	if eligibleCount == 0 {
		prepared.Attributes = slices.DeleteFunc(prepared.Attributes, isICEAnswerAttribute)
	}
	answered, err := inspectICEAnswer(offered, prepared)
	if err != nil {
		return nil, err
	}
	anyEnabled := false
	for i, section := range answered {
		medium := prepared.MediaDescriptions[i]
		if !section.Enabled() {
			stripICEMedia(medium, offered[i].Enabled() && !section.Rejected)
			continue
		}
		anyEnabled = true
		if hasLongICEAnswerUfrag(medium.Attributes) {
			return nil, fmt.Errorf("%w: outbound username fragment exceeds 32 characters at media position %d", ErrInvalidICE, i+1)
		}
	}
	if !anyEnabled {
		prepared.Attributes = slices.DeleteFunc(prepared.Attributes, isICEAnswerAttribute)
	}
	if hasLongICEAnswerUfrag(prepared.Attributes) {
		return nil, fmt.Errorf("%w: outbound session username fragment exceeds 32 characters", ErrInvalidICE)
	}
	return prepared, nil
}

// InspectICEExchange reports negotiated ICE in corresponding sections of a
// full offer and answer. Keep both documents stable during the call. The
// result owns its snapshots of both candidate lists.
func InspectICEExchange(offer, answer *sdp.SessionDescription) ([]ICEExchangeSection, error) {
	offered, err := inspectICEOffer(offer)
	if err != nil {
		return nil, err
	}
	answered, err := inspectICEAnswer(offered, answer)
	if err != nil {
		return nil, err
	}
	if err := validateAnswerShape(offer, answer); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidICE, err)
	}
	sections := make([]ICEExchangeSection, len(offered))
	for i := range offered {
		sections[i] = ICEExchangeSection{Offer: offered[i], Answer: answered[i]}
	}
	return sections, nil
}

func inspectICEOffer(offer *sdp.SessionDescription) ([]ICESection, error) {
	sections, err := InspectICE(offer)
	if err != nil {
		return nil, err
	}
	for i, section := range sections {
		if section.Mismatch {
			return nil, fmt.Errorf("%w: offer includes ice-mismatch at media position %d", ErrInvalidICE, i+1)
		}
	}
	return sections, nil
}

func validateICEAnswerAttributeBoundaries(answer *sdp.SessionDescription) error {
	containsLineBreak := func(attribute sdp.Attribute) bool {
		return strings.ContainsAny(attribute.Key, "\r\n") || strings.ContainsAny(attribute.Value, "\r\n")
	}
	if slices.ContainsFunc(answer.Attributes, containsLineBreak) {
		return fmt.Errorf("%w: answer session attribute contains a line break", ErrInvalidICE)
	}
	for i, medium := range answer.MediaDescriptions {
		if medium != nil && slices.ContainsFunc(medium.Attributes, containsLineBreak) {
			return fmt.Errorf("%w: answer attribute at media position %d contains a line break", ErrInvalidICE, i+1)
		}
	}
	return nil
}

func inspectICEAnswer(offer []ICESection, answer *sdp.SessionDescription) ([]ICESection, error) {
	sections, err := InspectICE(answer)
	if err != nil {
		return nil, err
	}
	if len(offer) != len(sections) {
		return nil, fmt.Errorf("%w: answer changes the number of media descriptions", ErrInvalidICE)
	}
	for i, section := range sections {
		if offer[i].MID != "" && section.MID != "" && offer[i].MID != section.MID {
			return nil, fmt.Errorf("%w: answer changes MID at media position %d", ErrInvalidICE, i+1)
		}
	}
	return sections, nil
}

func inheritICEAnswerCredentials(medium *sdp.MediaDescription, defaults ICECredentials) {
	if _, has := medium.Attribute(iceUfragAttribute); !has && defaults.UsernameFragment != "" {
		medium.Attributes = append(medium.Attributes, sdp.Attribute{Key: iceUfragAttribute, Value: defaults.UsernameFragment})
	}
	if _, has := medium.Attribute(icePasswordAttribute); !has && defaults.Password != "" {
		medium.Attributes = append(medium.Attributes, sdp.Attribute{Key: icePasswordAttribute, Value: defaults.Password})
	}
}

func stripICEMedia(medium *sdp.MediaDescription, preserveMismatch bool) {
	medium.Attributes = slices.DeleteFunc(medium.Attributes, func(a sdp.Attribute) bool {
		return isICEAnswerAttribute(a) && (!preserveMismatch || a.Key != iceMismatchAttribute)
	})
}

func isICEAnswerAttribute(a sdp.Attribute) bool {
	switch a.Key {
	case iceUfragAttribute, icePasswordAttribute, iceMismatchAttribute, "ice-pacing", "remote-candidates",
		sdp.AttrKeyICELite, sdp.AttrKeyICEOptions, sdp.AttrKeyCandidate, sdp.AttrKeyEndOfCandidates:
		return true
	default:
		return false
	}
}

func hasLongICEAnswerUfrag(attributes []sdp.Attribute) bool {
	return slices.ContainsFunc(attributes, func(a sdp.Attribute) bool {
		return a.Key == iceUfragAttribute && len(a.Value) > 32
	})
}
