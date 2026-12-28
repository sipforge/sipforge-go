package recording

import (
	"fmt"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

// VerifyOptions controls independent verification choices for SRC
// invitations. Legacy reception also applies to the service's initial
// recording dialogs.
type VerifyOptions struct {
	RequireRecording    bool
	RequireLabels       bool
	RequireMetadata     bool
	AllowLegacyMetadata bool
	Updates             UpdateOptions
}

// Verification reports whether the request was recognized as an SRC
// invitation. Offer is independently owned. Response is an owned, unsent
// refusal and must be submitted or released by the caller.
type Verification struct {
	Classified bool
	Offer      *sdp.SessionDescription
	Response   *sipforge.SendContext
}

// Service configures recording verification and prepares independent
// recording dialogs through one existing INVITE service.
type Service struct {
	invite   *invite.Service
	endpoint *sipforge.Endpoint
	options  VerifyOptions
}

// Register enables siprec support on the INVITE service's endpoint. Call
// outside endpoint callbacks. The service owns no separate transport or
// recording media resources.
func Register(sessions *invite.Service, options VerifyOptions) (*Service, error) {
	endpoint := sessions.Endpoint()
	if err := sessions.EnableUpdate(); err != nil {
		return nil, err
	}
	if err := endpoint.EnableSIPREC(); err != nil {
		return nil, err
	}
	return &Service{invite: sessions, endpoint: endpoint, options: options}, nil
}

// VerifySRC inspects a borrowed initial INVITE. A nil or zero service leaves
// the request unclassified. Required recording and invalid classified offers
// yield a prepared 400 and an error. Verification sends no response. The
// caller still owns SIP disposition and initial INVITE negotiation policy.
func (s *Service) VerifySRC(in *sipforge.ReceiveContext) (Verification, error) {
	if s == nil || s.endpoint == nil {
		return Verification{}, nil
	}
	if in == nil || !siprec.InitialInvite(in.Message()) {
		return Verification{}, ErrInvalidInvitation
	}
	result, err := s.inspectSRC(in.Message())
	if err == nil {
		return result, nil
	}
	response, prepareErr := s.endpoint.NewResponse(in, 400, "")
	if prepareErr != nil {
		return result, fmt.Errorf("%w: %w", err, prepareErr)
	}
	result.Response = response
	return result, err
}

func (s *Service) inspectSRC(message sipforge.MessageView) (Verification, error) {
	var result Verification
	result.Classified = RecognizeInvitation(message, SRC)
	if !result.Classified {
		if s.options.RequireRecording {
			return result, ErrInvalidInvitation
		}
		return result, nil
	}
	offer, err := invite.InspectDescription(message)
	if err != nil {
		return result, err
	}
	if offer == nil {
		return result, ErrInvalidDescription
	}
	if s.options.RequireLabels {
		if err := siprec.CheckOfferLabels(offer, true); err != nil {
			return result, err
		}
	}
	if s.options.RequireMetadata {
		metadata, present, err := FindMetadata(message, s.options.AllowLegacyMetadata)
		if err != nil {
			return result, err
		}
		if !present || len(metadata) == 0 {
			return result, fmt.Errorf("%w: recording metadata is required", ErrInvalidInvitation)
		}
	}
	result.Offer = offer
	return result, nil
}

// NewClient creates an independent recording dialog and its native client
// session. The caller owns the returned session.
func (s *Service) NewClient(role Role, dialog sipforge.ClientDialogOptions, options invite.SessionOptions) (*Session, error) {
	if s == nil || s.endpoint == nil || !role.valid() {
		return nil, ErrInvalidInvitation
	}
	local := dialog.Local
	if dialog.Contact.Type() == sip.HeaderInvalid && dialog.ContactText == nil && dialog.LocalText != nil {
		var err error
		local, err = siprec.ParseRoleHeader("From", dialog.LocalText)
		if err != nil {
			return nil, err
		}
	}
	if local.Type() != sip.HeaderInvalid {
		local, _ = siprec.TypedAddress(local, "From", sip.HeaderFrom)
	}
	contact, err := localContact(role, dialog.Contact, dialog.ContactText, local)
	if err != nil {
		return nil, err
	}
	dialog.Contact, dialog.ContactText = contact, nil
	branch, err := s.endpoint.NewClientDialog(dialog)
	if err != nil {
		return nil, err
	}
	defer branch.Release()
	options.RecordingRole = invite.RecordingRole(role)
	options.RecordingUpdates = s.updateProfile()
	session, err := s.invite.NewClient(branch, options)
	if err != nil {
		return nil, err
	}
	return &Session{Session: session, role: role, initiator: true}, nil
}

// NewServer creates a native session for a verified recording INVITE. Its
// role is the opposite of the recognized initiator. Use VerifySRC separately
// to obtain a prepared refusal for a rejected SRC invitation.
func (s *Service) NewServer(in *sipforge.ReceiveContext, options invite.ServerOptions) (*Session, error) {
	if s == nil || s.endpoint == nil || in == nil {
		return nil, ErrInvalidInvitation
	}
	message := in.Message()
	var role Role
	var offered *sdp.SessionDescription
	switch siprec.InvitationRole(message) {
	case siprec.SRC:
		result, err := s.inspectSRC(message)
		if err != nil {
			return nil, err
		}
		role, offered = SRS, result.Offer
	case siprec.SRS:
		offer, err := invite.InspectDescription(message)
		if err != nil {
			return nil, err
		}
		if offer != nil {
			return nil, ErrInvalidDescription
		}
		role = SRC
	default:
		return nil, ErrInvalidInvitation
	}
	_, to, _ := siprec.SingleAddressRow(message, "To", "t")
	to, _ = siprec.TypedAddress(to, "To", sip.HeaderTo)
	contact, err := localContact(role, options.Dialog.Contact, options.Dialog.ContactText, to)
	if err != nil {
		return nil, err
	}
	options.Dialog.Contact, options.Dialog.ContactText = contact, nil
	options.RecordingRole = invite.RecordingRole(role)
	options.RecordingUpdates = s.updateProfile()
	options.RecordingMetadata = options.RecordingUpdates.Metadata
	session, err := s.invite.NewServer(in, options)
	if err != nil {
		return nil, err
	}
	return &Session{Session: session, role: role, initialOffer: offered}, nil
}
