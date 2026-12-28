package invite

import (
	"context"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// A registration follows the initial transaction independently of the session
// handle. The service mutex protects membership and destruction.
type serverInviteMembership struct {
	key          sipforge.TransactionKey
	dialog       sipforge.DialogKey
	cseq         uint32
	session      *sessionRecord
	modification *modification
	transaction  *sipforge.Transaction
	destroyed    bool
}

func (s *Service) registerServerInvite(member *serverInviteMembership, identity sipforge.TransactionInfo, dialog sipforge.DialogKey, r *sessionRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return sipforge.ErrEndpointClosed
	}
	if member.destroyed {
		return sipforge.ErrTransactionState
	}
	member.key, member.cseq, member.dialog, member.session = identity.Key, identity.CSeq, dialog, r
	if s.serverINVITEs == nil {
		s.serverINVITEs = make(map[sipforge.TransactionKey]*serverInviteMembership)
	}
	s.serverINVITEs[member.key] = member
	return nil
}

func (s *Service) retireServerInvite(member *serverInviteMembership) {
	s.mu.Lock()
	defer s.mu.Unlock()
	member.destroyed = true
	if s.serverINVITEs[member.key] == member {
		delete(s.serverINVITEs, member.key)
	}
}

func (s *Service) receiveSessionCancel(in *sipforge.ReceiveContext) bool {
	message := in.Message()
	if message == nil || message.Method().Kind() != sip.MethodCancel {
		return false
	}
	key, _, _ := invitationWireIdentity(message, true)
	target := s.endpoint.FindCancelTarget(in)
	if target == nil {
		return false
	}
	defer target.Release()
	dialog := target.Dialog()
	if dialog == nil {
		return false
	}
	defer dialog.Release()
	info, dialogKey := target.Info(), dialog.Info().Key
	s.mu.Lock()
	member := s.serverINVITEs[info.Key]
	matched := member != nil && member.cseq == info.CSeq && member.dialog == dialogKey &&
		key.CallID == dialogKey.CallID && key.RemoteTag == dialogKey.RemoteTag &&
		(member.modification == nil && key.LocalTag == "" ||
			member.modification != nil && key.LocalTag == dialogKey.LocalTag)
	s.mu.Unlock()
	if !matched {
		return false
	}
	if member.modification != nil {
		member.session.respondReinviteCancel(in, member.modification)
		return true
	}

	// The root INVITE lane arbitrates CANCEL against a final response. The
	// independent CANCEL response reports transaction progress. If the root
	// sends 487, the original INVITE transmit event disconnects the session.
	_, _, _ = s.endpoint.RespondToCancel(context.Background(), in, sipforge.StatefulResponseOptions{OnEvent: member.session.reportTransaction})
	return true
}

func (r *sessionRecord) submitServerRefusal(ctx context.Context, out *sipforge.SendContext, cause Cause) error {
	_, _, err := r.sendInitialServerResponse(ctx, out, &cause)
	return err
}

func (r *sessionRecord) commitServerEndLocked(attempt *serverSubmission) {
	r.end.status = attempt.code
	if attempt.refusal != nil {
		r.end.localCause = *attempt.refusal
	}
}
