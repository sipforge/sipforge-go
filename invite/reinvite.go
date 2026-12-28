package invite

import (
	"errors"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// ReinviteMode selects response ownership for an incoming re-INVITE.
type ReinviteMode uint8

const (
	ReinviteManual    ReinviteMode = iota // The application sends responses explicitly.
	ReinviteAutomatic                     // The service sends success once it has an answer or local offer.
)

// ReinviteEvent describes one incoming modification. Request is an owned
// read-only snapshot and Offer is an independently owned description when
// the request contains an offer.
type ReinviteEvent struct {
	CSeq    uint32
	Request sipforge.MessageView
	Offer   *sdp.SessionDescription
}

// ReinviteOptions controls one outgoing modification.
type ReinviteOptions struct {
	// RetryOn491 permits one new attempt after a randomized glare delay.
	RetryOn491 bool
}

// modification belongs to one INVITE exchange regardless of which role
// originally established the dialog. The session mutex protects its state.
type modification struct {
	role                                sipforge.TransactionRole
	tx                                  *sipforge.Transaction
	cseq                                uint32
	offer, remoteOffer, answer, preview *sdp.SessionDescription
	client                              reinviteClientState
	server                              reinviteServerState
}

// Descriptions returns independently owned copies of the active local and
// remote SDP. A pending modification leaves this pair intact.
func (s *Session) Descriptions() (local, remote *sdp.SessionDescription) {
	r, err := s.session()
	if err != nil {
		return nil, nil
	}
	r.mu.Lock()
	l, p := r.localActive, r.remoteActive
	r.mu.Unlock()
	local, _ = cloneDescription(l)
	remote, _ = cloneDescription(p)
	return local, remote
}

func (r *sessionRecord) canReinviteLocked() bool {
	return r.canContinueReinviteLocked() && r.end.bye == nil
}

func (r *sessionRecord) canContinueReinviteLocked() bool {
	return r.state == Confirmed && !r.end.participationEnded && !r.end.automatic &&
		r.end.pendingPeer == nil
}

type reinviteDialogLoss struct {
	cause    Cause
	response sipforge.MessageView
}

func (r *sessionRecord) failReinviteDialog(cause Cause, response sipforge.MessageView) {
	if cause.Code == 0 {
		cause.Code = 408
		cause.Reason = sip.DefaultReasonPhrase(cause.Code)
	}
	r.mu.Lock()
	if !r.canContinueReinviteLocked() {
		r.mu.Unlock()
		return
	}
	r.end.automatic = true
	r.end.localCause = cause
	r.end.status = cause.Code
	loss := reinviteDialogLoss{cause: cause, response: response}
	if queued := r.end.bye; queued != nil {
		queued.loss = &loss
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	r.sendReinviteLossBYE(loss)
}

func (r *sessionRecord) sendReinviteLossBYE(loss reinviteDialogLoss) {
	r.mu.Lock()
	if r.state == Disconnected {
		r.mu.Unlock()
		return
	}
	dialog, preferred, tls := r.dialog.Retain(), r.end.flow.Retain(), r.end.tls
	r.mu.Unlock()
	defer dialog.Release()
	r.endPendingServerReinvite()
	r.endPendingServerUpdate()
	r.sendDialogBYE(dialog, preferred, tls, loss.cause.Code, true, func(err error) {
		r.mu.Lock()
		cause := loss.cause
		cause.Err = errors.Join(cause.Err, err)
		r.end.localCause = cause
		r.setStateLocked(Disconnected, cause, loss.response)
		r.mu.Unlock()
		r.finishDialogEnd(false)
	})
}
