package invite

import (
	"fmt"

	"github.com/pion/sdp/v3"
)

// ICEGeneration describes a media section's effective credential change.
type ICEGeneration uint8

const (
	ICEInactive  ICEGeneration = iota // The next description has no active ICE on this section.
	ICENew                            // The section starts a new ICE exchange.
	ICEUnchanged                      // The section retains the same effective credentials.
	ICERestarted                      // Both effective credentials changed on a continuing section.
)

// CompareICEGenerations compares two full descriptions from the same sender
// and returns one result per media section in next. Pass nil for previous
// to inspect an initial offer. Keep the inputs stable through the call.
// Removed positions, conflicting retained MIDs and a change to only one
// effective credential return ErrInvalidICE.
func CompareICEGenerations(previous, next *sdp.SessionDescription) ([]ICEGeneration, error) {
	nextSections, err := InspectICE(next)
	if err != nil {
		return nil, err
	}
	var previousSections []ICESection
	if previous != nil {
		previousSections, err = InspectICE(previous)
		if err != nil {
			return nil, err
		}
	}
	if len(nextSections) < len(previousSections) {
		return nil, fmt.Errorf("%w: updated description removed media positions", ErrInvalidICE)
	}
	result := make([]ICEGeneration, len(nextSections))
	for i, section := range nextSections {
		if !section.Enabled() {
			continue
		}
		if i >= len(previousSections) || !previousSections[i].Enabled() {
			result[i] = ICENew
			continue
		}
		prior := previousSections[i]
		if prior.MID != "" && section.MID != "" && prior.MID != section.MID {
			return nil, fmt.Errorf("%w: media position %d changed its MID", ErrInvalidICE, i+1)
		}
		usernameChanged := prior.Credentials.UsernameFragment != section.Credentials.UsernameFragment
		passwordChanged := prior.Credentials.Password != section.Credentials.Password
		switch {
		case usernameChanged && passwordChanged:
			result[i] = ICERestarted
		case !usernameChanged && !passwordChanged:
			result[i] = ICEUnchanged
		default:
			return nil, fmt.Errorf("%w: media position %d changed only one ICE credential", ErrInvalidICE, i+1)
		}
	}
	return result, nil
}
