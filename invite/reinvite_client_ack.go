package invite

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/sip"
)

func (r *sessionRecord) receiveReinviteSuccess(m *modification, in *sipforge.ReceiveContext, deferred bool) {
	r.mu.Lock()
	if m.client.accepted {
		replay := m.client.ackReplay
		if replay == nil && m.client.ackBusy {
			m.client.ackRepeats++
		}
		r.mu.Unlock()
		if replay != nil {
			_ = replay.Repeat(context.Background())
		} else {
			r.maybeAutoReinviteACK(m)
		}
		return
	}
	if r.mod != m || m.tx == nil {
		r.mu.Unlock()
		return
	}
	key := reliableClientKey{invite: m.tx.Info().Key, dialog: r.dialog.Info().Key}
	r.mu.Unlock()
	if !deferred && r.deferReliableClientFinal(key, in, func() (func(*sipforge.ReceiveContext), func()) {
		return func(snapshot *sipforge.ReceiveContext) { r.receiveReinviteSuccess(m, snapshot, true) }, func() {}
	}) == finalParked {
		return
	}
	r.finishReliableClientInvite(key.invite)
	r.mu.Lock()
	reliablyNegotiated := r.reliableClientMediaLocked(key.invite, key.dialog) != nil
	r.mu.Unlock()
	var description *sdp.SessionDescription
	var mediaErr error
	if !reliablyNegotiated {
		description, mediaErr = InspectDescription(in.Message())
		if mediaErr == nil && description == nil {
			mediaErr = fmt.Errorf("%w: missing SDP in re-INVITE success", ErrInvalidDescription)
		}
	}
	r.mu.Lock()
	if r.mod != m || m.tx == nil {
		r.mu.Unlock()
		return
	}
	m.client.accepted = true
	m.client.cancel = nil
	if role := r.options.RecordingRole; role.Valid() {
		mediaErr = errors.Join(m.client.mediaErr, mediaErr, siprec.CheckContact(in.Message(), role.Peer(), false))
		if mediaErr == nil && m.offer == nil && description != nil {
			mediaErr = validateRecordingUpdateOffer(role.Peer(), r.remoteActive, description)
		}
	}
	if r.canContinueReinviteLocked() && r.dialog.Info().Key == key.dialog {
		r.learnClientUpdateCapabilities(r.dialog, in.Message())
	}
	if reliable := r.reliableClientMediaLocked(key.invite, key.dialog); reliable != nil && (mediaErr == nil || !r.options.RecordingRole.Valid()) {
		m.client.reliableMedia = reliable
		mediaErr = nil
	} else if mediaErr == nil {
		if m.offer == nil {
			m.remoteOffer = description
			if !m.client.ended && r.canContinueReinviteLocked() {
				r.notifyOfferLocked(description, m.cseq)
			}
		} else {
			if m.preview != nil {
				description = m.preview
			}
			mediaErr = validateInitialAnswer(m.offer, description, r.options.RecordingRole.Peer())
			if mediaErr == nil {
				m.client.remoteAnswer = description
			}
		}
	} else if r.options.RecordingRole.Valid() && m.offer == nil && description != nil {
		// Complete SIP acknowledgment without adopting an invalid offer.
		m.remoteOffer, m.answer = description, rejectingDescription(description)
	}
	m.client.mediaErr = mediaErr
	r.emitLocked(func(*Session) {
		r.mu.Lock()
		m.client.ackReady = r.mod == m && m.tx != nil
		r.mu.Unlock()
		r.maybeAutoReinviteACK(m)
	})
	r.mu.Unlock()
	r.flushNotifications()
}

func (r *sessionRecord) canStageClientReinviteAnswerLocked(m *modification) bool {
	return r.mod == m && m.role == sipforge.TransactionClient && r.canContinueReinviteLocked() &&
		m.client.accepted && !m.client.ended && m.remoteOffer != nil && !m.client.ackBusy
}

func (r *sessionRecord) clientReinviteWireLocked(key sipforge.DialogKey, cseq uint32, method sip.MethodKind) (*sdp.SessionDescription, bool) {
	m := r.mod
	if m == nil || m.role != sipforge.TransactionClient || r.dialog.Info().Key != key {
		return nil, false
	}
	if method == sip.MethodInvite && m.tx == nil {
		// The dialog derives the exact next CSeq at submission time.
		return m.offer, true
	}
	if method == sip.MethodAck && m.cseq == cseq && m.client.ackBusy {
		return m.answer, true
	}
	return nil, false
}

func (r *sessionRecord) maybeAutoReinviteACK(m *modification) {
	if !r.retain() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.service.endpoint.TransactionTimers().TD)
	r.mu.Lock()
	if r.mod != m || m.tx == nil || !m.client.ackReady || m.client.ackBusy || m.client.ackReplay != nil {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return
	}
	if m.remoteOffer != nil {
		if (m.client.ended || !r.canContinueReinviteLocked()) && !m.client.rejected {
			m.answer = rejectingDescription(m.remoteOffer)
			m.client.rejected = true
		}
		if m.answer == nil {
			r.mu.Unlock()
			cancel()
			r.release(false)
			return
		}
	}
	m.client.ackBusy, m.client.ackCancel = true, cancel
	tx := m.tx.Retain()
	dialog, preferred, tls := r.dialog.Retain(), m.client.flow.Retain(), m.client.tls
	answer := m.answer
	r.mu.Unlock()
	defer tx.Release()

	op := &reinviteACKSend{r: r, m: m, dialog: dialog, preferred: preferred, cancel: cancel}
	out, err := dialog.PrepareSuccessACK(tx)
	if err == nil && answer != nil {
		err = setReinviteBody(out, answer)
	}
	if err == nil {
		err = r.locateModificationRequest(ctx, out, preferred, tls, func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
			if err != nil {
				out.Release()
				op.finish(nil, err)
				return
			}
			op.send(ctx, out, transport, peer)
		})
	}
	if err != nil {
		out.Release()
		op.finish(nil, err)
	}
}

// A reliable write can complete before SendSuccessACKWithReplay returns the
// exact replay. Publish only after both parts of the operation have settled.
type reinviteACKSend struct {
	r         *sessionRecord
	m         *modification
	dialog    *sipforge.Dialog
	preferred *sipforge.Transport
	cancel    context.CancelFunc

	mu        sync.Mutex
	returned  bool
	completed bool
	writeErr  error
	replay    *sipforge.InviteReplay
}

func (op *reinviteACKSend) send(ctx context.Context, out *sipforge.SendContext, transport *sipforge.Transport, peer netip.AddrPort) {
	r := op.r
	r.mu.Lock()
	active := r.mod == op.m && op.m.tx != nil
	r.mu.Unlock()
	if !active {
		out.Release()
		op.finish(nil, sipforge.ErrDialogState)
		return
	}
	result, pending, replay, err := op.dialog.SendSuccessACKWithReplay(ctx, out, transport, peer, op.complete)
	if err != nil {
		out.Release()
		op.finish(replay, err)
		return
	}
	if !pending {
		op.finish(replay, result.Err)
		return
	}
	op.mu.Lock()
	op.returned, op.replay = true, replay
	completed, writeErr := op.completed, op.writeErr
	op.mu.Unlock()
	if completed {
		op.finish(replay, writeErr)
	}
}

func (op *reinviteACKSend) complete(_ *sipforge.SendContext, result sipforge.TransportSendResult) {
	op.mu.Lock()
	op.completed, op.writeErr = true, result.Err
	returned, replay := op.returned, op.replay
	op.mu.Unlock()
	if returned {
		op.finish(replay, result.Err)
	}
}

func (op *reinviteACKSend) finish(replay *sipforge.InviteReplay, err error) {
	defer op.r.release(false)
	defer op.dialog.Release()
	defer op.preferred.Release()
	defer op.cancel()
	r, m := op.r, op.m
	r.mu.Lock()
	m.client.ackBusy, m.client.ackCancel = false, nil
	count := m.client.ackRepeats
	m.client.ackRepeats = 0
	if err != nil || m.tx == nil {
		m.client.ackErr = err
		r.mu.Unlock()
		replay.Release()
		return
	}
	m.client.ackReplay = replay
	settled := r.mod == m
	commit := settled && r.canContinueReinviteLocked() && !m.client.ended && !m.client.rejected
	if settled {
		r.mod = nil
	}
	if commit {
		switch {
		case m.client.reliableMedia != nil:
			if media := m.client.reliableMedia; !media.published {
				r.setActiveDescriptionsLocked(media.local, media.remote)
				media.published = true
			}
			r.notifyReliableClientMediaLocked(m.client.reliableMedia)
		case m.client.mediaErr != nil:
			r.notifyExchangeLocked(ExchangeResult{Local: m.offer, Err: m.client.mediaErr})
		case m.offer != nil:
			r.setActiveDescriptionsLocked(m.offer, m.client.remoteAnswer)
			r.notifyExchangeLocked(ExchangeResult{Local: m.offer, Remote: m.client.remoteAnswer})
		default:
			r.setActiveDescriptionsLocked(m.answer, m.remoteOffer)
			r.notifyExchangeLocked(ExchangeResult{Local: m.answer, Remote: m.remoteOffer})
		}
	}
	r.mu.Unlock()
	if commit {
		r.flushNotifications()
	}
	for range count {
		if err := replay.Repeat(context.Background()); err != nil {
			break
		}
	}
}
