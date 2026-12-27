package invite

import (
	"fmt"
	"slices"
	"strings"

	"github.com/pion/sdp/v3"
)

// TrickleICEMode selects the initial candidate policy for a local SDP.
type TrickleICEMode uint8

const (
	// TrickleICEHalf uses the application's complete initial candidate set.
	TrickleICEHalf TrickleICEMode = iota
	// TrickleICEFull allows ICE media to start without any candidate.
	TrickleICEFull
)

const trickleICEAttributeOption = "trickle"

// PrepareTrickleICE returns an owned full SDP with the session trickle ICE
// option. Keep description stable during the call. Each media section needs
// a distinct MID. In half mode each enabled ICE section needs a candidate
// from the application. In full mode a section awaiting its first candidate
// uses port 9 and omits the media-level RTCP destination.
func PrepareTrickleICE(description *sdp.SessionDescription, mode TrickleICEMode) (*sdp.SessionDescription, error) {
	if mode != TrickleICEHalf && mode != TrickleICEFull {
		return nil, fmt.Errorf("%w: unknown initial candidate mode", ErrInvalidTrickleICE)
	}
	if description == nil {
		return nil, fmt.Errorf("%w: missing SDP document", ErrInvalidTrickleICE)
	}
	if err := validateICEAnswerAttributeBoundaries(description); err != nil {
		return nil, fmt.Errorf("%w: invalid SDP attribute boundary", ErrInvalidTrickleICE)
	}
	sections, err := InspectICE(description)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidTrickleICE, err)
	}
	if hasLongICEAnswerUfrag(description.Attributes) {
		return nil, fmt.Errorf("%w: outbound session username fragment exceeds 32 characters", ErrInvalidTrickleICE)
	}
	for i, section := range sections {
		if section.MID == "" {
			return nil, fmt.Errorf("%w: missing MID at media position %d", ErrInvalidTrickleICE, i+1)
		}
		if hasLongICEAnswerUfrag(description.MediaDescriptions[i].Attributes) {
			return nil, fmt.Errorf("%w: outbound username fragment exceeds 32 characters at media position %d", ErrInvalidTrickleICE, i+1)
		}
		if mode == TrickleICEHalf && section.Enabled() && len(section.Candidates) == 0 {
			return nil, fmt.Errorf("%w: half trickle needs an initial candidate at media position %d", ErrInvalidTrickleICE, i+1)
		}
	}
	prepared, err := cloneDescription(description)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidTrickleICE, err)
	}
	addTrickleICEAttribute(prepared)
	if mode == TrickleICEFull {
		for i, section := range sections {
			if section.Enabled() && len(section.Candidates) == 0 {
				medium := prepared.MediaDescriptions[i]
				medium.MediaName.Port.Value = 9
				medium.Attributes = slices.DeleteFunc(medium.Attributes, func(a sdp.Attribute) bool {
					return a.Key == "rtcp"
				})
			}
		}
	}
	return prepared, nil
}

func addTrickleICEAttribute(description *sdp.SessionDescription) {
	first := -1
	for i, attribute := range description.Attributes {
		if attribute.Key != sdp.AttrKeyICEOptions {
			continue
		}
		for token := range strings.FieldsSeq(attribute.Value) {
			if token == trickleICEAttributeOption {
				return
			}
		}
		if first < 0 {
			first = i
		}
	}
	if first < 0 {
		description.Attributes = append(description.Attributes, sdp.NewAttribute(sdp.AttrKeyICEOptions, trickleICEAttributeOption))
		return
	}
	attribute := &description.Attributes[first]
	if attribute.Value != "" {
		attribute.Value += " "
	}
	attribute.Value += trickleICEAttributeOption
}
