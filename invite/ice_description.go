package invite

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"github.com/pion/sdp/v3"
)

const (
	iceUfragAttribute    = "ice-ufrag"
	icePasswordAttribute = "ice-pwd"
	iceMismatchAttribute = "ice-mismatch"
)

// ErrInvalidICE identifies incomplete, malformed or ambiguous ICE information
// in a full session description.
var ErrInvalidICE = errors.New("invalid SDP ICE information")

// ICECredentials holds the effective username fragment and password for one
// media section.
type ICECredentials struct {
	UsernameFragment string
	Password         string
}

// ICESection describes the ICE attributes of one SDP media section.
// Candidates contains the original attribute values in their original order.
type ICESection struct {
	MID             string
	Credentials     ICECredentials
	Candidates      []string
	EndOfCandidates bool
	Mismatch        bool
	Rejected        bool
}

// Enabled reports whether this section has both effective ICE credentials
// and is neither rejected nor marked as an ICE mismatch.
func (s ICESection) Enabled() bool {
	return !s.Rejected && !s.Mismatch && s.Credentials.UsernameFragment != "" && s.Credentials.Password != ""
}

// InspectICE returns an owned snapshot for each media section in SDP order.
// Each media-level credential independently overrides its session default.
// Keep description stable during the call. InspectICE leaves it unchanged
// and does not interpret candidate details or perform connectivity checks.
func InspectICE(description *sdp.SessionDescription) ([]ICESection, error) {
	if description == nil {
		return nil, fmt.Errorf("%w: missing SDP document", ErrInvalidICE)
	}
	defaults, err := inspectICECredentials(description.Attributes)
	if err != nil {
		return nil, fmt.Errorf("session ICE credentials: %w", err)
	}
	sessionComplete := false
	for _, attribute := range description.Attributes {
		switch attribute.Key {
		case sdp.AttrKeyEndOfCandidates:
			if attribute.Value != "" {
				return nil, fmt.Errorf("%w: end-of-candidates must be a property attribute", ErrInvalidICE)
			}
			sessionComplete = true
		case iceMismatchAttribute:
			return nil, fmt.Errorf("%w: ice-mismatch belongs to a media section", ErrInvalidICE)
		}
	}

	sections := make([]ICESection, len(description.MediaDescriptions))
	mids := make(map[string]struct{}, len(sections))
	passwords := make(map[string]string, len(sections))
	for i, medium := range description.MediaDescriptions {
		section, err := inspectICEMedia(medium, defaults)
		if err != nil {
			return nil, fmt.Errorf("ICE media section %d: %w", i+1, err)
		}
		if section.MID != "" {
			if _, duplicate := mids[section.MID]; duplicate {
				return nil, fmt.Errorf("%w: repeated MID in media section %d", ErrInvalidICE, i+1)
			}
			mids[section.MID] = struct{}{}
		}
		if section.Enabled() {
			section.EndOfCandidates = section.EndOfCandidates || sessionComplete
			ufrag, password := section.Credentials.UsernameFragment, section.Credentials.Password
			if previous, found := passwords[ufrag]; found && previous != password {
				return nil, fmt.Errorf("%w: conflicting passwords for a shared username fragment in media section %d", ErrInvalidICE, i+1)
			}
			passwords[ufrag] = password
		}
		sections[i] = section
	}
	return sections, nil
}

func inspectICECredentials(attributes []sdp.Attribute) (ICECredentials, error) {
	var credentials ICECredentials
	for _, attribute := range attributes {
		var field *string
		var minimum int
		switch attribute.Key {
		case iceUfragAttribute:
			field, minimum = &credentials.UsernameFragment, 4
		case icePasswordAttribute:
			field, minimum = &credentials.Password, 22
		default:
			continue
		}
		if *field != "" {
			return ICECredentials{}, fmt.Errorf("%w: repeated %s", ErrInvalidICE, attribute.Key)
		}
		if !validICECredential(attribute.Value, minimum, 256) {
			return ICECredentials{}, fmt.Errorf("%w: invalid %s", ErrInvalidICE, attribute.Key)
		}
		*field = strings.Clone(attribute.Value)
	}
	return credentials, nil
}

func inspectICEMedia(medium *sdp.MediaDescription, defaults ICECredentials) (ICESection, error) {
	if medium == nil {
		return ICESection{}, fmt.Errorf("%w: missing SDP media description", ErrInvalidICE)
	}
	credentials, err := inspectICECredentials(medium.Attributes)
	if err != nil {
		return ICESection{}, err
	}
	section := ICESection{
		Rejected: medium.MediaName.Port.Value == 0,
		Credentials: ICECredentials{
			UsernameFragment: cmp.Or(credentials.UsernameFragment, defaults.UsernameFragment),
			Password:         cmp.Or(credentials.Password, defaults.Password),
		},
	}
	for _, attribute := range medium.Attributes {
		switch attribute.Key {
		case sdp.AttrKeyMID:
			if section.MID != "" {
				return ICESection{}, fmt.Errorf("%w: repeated MID", ErrInvalidICE)
			}
			if !validSDPToken([]byte(attribute.Value)) {
				return ICESection{}, fmt.Errorf("%w: invalid MID", ErrInvalidICE)
			}
			section.MID = strings.Clone(attribute.Value)
		case sdp.AttrKeyCandidate:
			section.Candidates = append(section.Candidates, strings.Clone(attribute.Value))
		case sdp.AttrKeyEndOfCandidates:
			if attribute.Value != "" {
				return ICESection{}, fmt.Errorf("%w: end-of-candidates must be a property attribute", ErrInvalidICE)
			}
			section.EndOfCandidates = true
		case iceMismatchAttribute:
			if attribute.Value != "" {
				return ICESection{}, fmt.Errorf("%w: ice-mismatch must be a property attribute", ErrInvalidICE)
			}
			section.Mismatch = true
		}
	}
	hasICE := section.Credentials.UsernameFragment != "" || section.Credentials.Password != "" || len(section.Candidates) != 0
	if hasICE && !section.Rejected && !section.Mismatch && !section.Enabled() {
		return ICESection{}, fmt.Errorf("%w: ICE media requires both effective credentials", ErrInvalidICE)
	}
	return section, nil
}

func validICECredential(value string, minimum, maximum int) bool {
	if len(value) < minimum || len(value) > maximum {
		return false
	}
	for i := range len(value) {
		b := value[i]
		switch {
		case 'A' <= b && b <= 'Z', 'a' <= b && b <= 'z', '0' <= b && b <= '9', b == '+', b == '/':
		default:
			return false
		}
	}
	return true
}
