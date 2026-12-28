package recording

import (
	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/invite"
)

// Session owns the native INVITE session for one recording dialog. Use the
// embedded session for transmission, callbacks, ACK and termination. Do not
// copy the handle or replace the embedded session. Serialize Release with
// other operations, as on the native session.
type Session struct {
	*invite.Session
	role         Role
	initiator    bool
	initialOffer *sdp.SessionDescription
}

// Role returns the local recording role, or zero for an invalid receiver.
func (s *Session) Role() Role {
	if s == nil || s.Session == nil {
		return 0
	}
	return s.role
}

// Release drops this recording handle's native session reference.
func (s *Session) Release() {
	if s != nil && s.Session != nil {
		s.Session.Release()
		s.Session = nil
		s.initialOffer = nil
	}
}

// PrepareInvite prepares an SRC offer with optional metadata or an
// offerless SRS invitation. Keep the inputs stable until the call returns.
// The caller owns the send reference.
func (s *Session) PrepareInvite(description *sdp.SessionDescription, metadata []byte) (*sipforge.SendContext, error) {
	if s.Role() == 0 || !s.initiator {
		return nil, ErrInvalidInvitation
	}
	switch s.role {
	case SRC:
		if err := siprec.CheckOfferLabels(description, false); err != nil {
			return nil, err
		}
	case SRS:
		if description != nil || metadata != nil {
			return nil, ErrInvalidDescription
		}
	}
	out, err := s.Session.PrepareInvite(nil)
	if err != nil {
		return nil, err
	}
	if err := addSIPRECRequirement(out.Message()); err != nil {
		out.Release()
		return nil, err
	}
	if description != nil {
		if err := SetBody(out.Message(), description, metadata); err != nil {
			out.Release()
			return nil, err
		}
	}
	return out, nil
}

// PrepareResponse prepares an initial recording response. A success from an
// SRC responding to an offerless SRS carries its offer and optional metadata.
// A successful SRS response answers the initial SRC offer. The caller owns
// the returned send reference, including native prepared timer refusals.
func (s *Session) PrepareResponse(code int, reason string, description *sdp.SessionDescription, metadata []byte) (*sipforge.SendContext, error) {
	if s.Role() == 0 || s.initiator {
		return nil, ErrInvalidInvitation
	}
	success := code >= 200 && code < 300
	if metadata != nil && (s.role != SRC || !success) {
		return nil, ErrInvalidInvitation
	}
	if success && s.role == SRC {
		if err := siprec.CheckOfferLabels(description, false); err != nil {
			return nil, err
		}
	}
	if success && s.role == SRS && description != nil {
		if err := ValidateSRSAnswer(s.initialOffer, description); err != nil {
			return nil, err
		}
	}
	out, err := s.Session.PrepareResponse(code, reason, description)
	if err != nil {
		return out, err
	}
	if success && s.role == SRS && description == nil {
		answer, err := invite.InspectDescription(out.Message())
		if err == nil {
			err = ValidateSRSAnswer(s.initialOffer, answer)
		}
		if err != nil {
			out.Release()
			return nil, err
		}
	}
	if metadata != nil {
		if err := SetBody(out.Message(), description, metadata); err != nil {
			out.Release()
			return nil, err
		}
	}
	return out, nil
}
