package invite

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
)

// PrepareACK acquires a reference to the successful dialog ACK. For a late
// offer, call SetAnswer or RejectOffer before preparing the ACK. Preparation
// leaves the session Connecting. A repeated preparation refers to the same
// draft. Serialize edits and submission across its references.
func (s *Session) PrepareACK() (*sipforge.SendContext, error) {
	r, err := s.session()
	if err != nil {
		return nil, err
	}
	return r.prepareInitialACK()
}

func (r *sessionRecord) prepareInitialACK() (*sipforge.SendContext, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	attempt := r.client.attempt
	if !r.initialACKAllowedLocked(attempt) {
		return nil, sipforge.ErrDialogState
	}
	if attempt.ackDraft != nil {
		return attempt.ackDraft.Retain(), nil
	}
	out, err := r.dialog.PrepareSuccessACK(attempt.tx)
	if err != nil {
		return nil, err
	}
	if answer := r.pendingAnswer; answer != nil {
		body, err := NewDescriptionBody(answer)
		if err == nil {
			err = out.Message().SetBody(body)
		}
		if err != nil {
			out.Release()
			return nil, err
		}
	}
	attempt.ackDraft = out
	return out.Retain(), nil
}

func (r *sessionRecord) initialACKAllowedLocked(attempt *initialClientAttempt) bool {
	return r.role == sipforge.TransactionClient && r.state == Connecting && attempt != nil &&
		attempt.tx != nil && !attempt.ackBusy && attempt.ackReplay == nil &&
		(r.pendingRemoteOffer == nil || r.pendingAnswer != nil)
}

// SendACK submits a prepared ACK for the selected successful dialog. A nil
// result transfers the caller's send reference to the session, including
// when routing or writing is pending. An immediate error preserves that
// reference. The supplied context applies to route selection and writing.
func (s *Session) SendACK(ctx context.Context, out *sipforge.SendContext) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	return r.sendInitialACK(ctx, out)
}

func (r *sessionRecord) maybeAutoACK() {
	r.mu.Lock()
	attempt := r.client.attempt
	ready := r.options.OnACK == nil && r.initialACKAllowedLocked(attempt) && attempt.ackReady
	r.mu.Unlock()
	if !ready {
		return
	}
	out, err := r.prepareInitialACK()
	if err != nil {
		return
	}
	if err := r.sendInitialACK(context.Background(), out); err != nil {
		out.Release()
	}
}

func (r *sessionRecord) sendInitialACK(ctx context.Context, out *sipforge.SendContext) error {
	message := out.Message()
	if ctx == nil || message == nil {
		return sipforge.ErrInvalidTransaction
	}
	if !r.retain() {
		return sipforge.ErrDialogState
	}
	ctx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	attempt := r.client.attempt
	if !r.initialACKAllowedLocked(attempt) || attempt.ackDraft == nil || attempt.ackDraft.Message() != message {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return sipforge.ErrDialogState
	}
	actual, err := InspectDescription(message)
	if err == nil && !clientDescriptionsEqual(actual, r.pendingAnswer) {
		err = fmt.Errorf("%w: ACK does not carry the selected answer", ErrInvalidDescription)
	}
	if err != nil {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return err
	}
	attempt.ackBusy = true
	attempt.ackCancel = cancel
	dialog := r.dialog.Retain()
	preferred := attempt.transport.Retain()
	answer, reject, tls := r.pendingAnswer, r.rejectAnswer, attempt.tls
	held := out.Retain()
	r.mu.Unlock()

	op := &initialACKSend{
		r: r, attempt: attempt, dialog: dialog, preferred: preferred, cancel: cancel,
		answer: answer, reject: reject, tls: tls,
	}
	if err := r.locateDialogRequest(ctx, held, preferred, tls, func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
		if err != nil {
			held.Release()
			op.settleRoute(nil, false, err)
			return
		}
		op.dispatch(ctx, held, transport, peer)
	}); err != nil {
		held.Release()
		op.settleRoute(nil, false, err)
	}
	return op.settleCaller(out)
}

// One ACK operation owns its handles independently of the attempt and of the
// transaction. Completion waits until routing and writing have settled and
// the SendACK call has decided ownership of the caller's handle. A pending
// write can complete before the transport call returns the replay.
type initialACKSend struct {
	r         *sessionRecord
	attempt   *initialClientAttempt
	dialog    *sipforge.Dialog
	preferred *sipforge.Transport
	cancel    context.CancelFunc
	tls       *sipforge.TLSClientPolicy
	answer    *sdp.SessionDescription
	reject    bool
	byeFlow   *sipforge.Transport

	mu            sync.Mutex
	callerSettled bool
	routeSettled  bool
	writeSettled  bool
	routeErr      error
	writeErr      error
	replay        *sipforge.InviteReplay
}

func (op *initialACKSend) dispatch(ctx context.Context, out *sipforge.SendContext, transport *sipforge.Transport, peer netip.AddrPort) {
	r := op.r
	r.mu.Lock()
	active := r.client.attempt == op.attempt && r.state == Connecting
	r.mu.Unlock()
	if !active {
		out.Release()
		op.settleRoute(nil, false, sipforge.ErrDialogState)
		return
	}
	op.byeFlow = transport.Retain()
	result, pending, replay, err := op.dialog.SendSuccessACKWithReplay(ctx, out, transport, peer, op.complete)
	if err != nil {
		out.Release()
		op.settleRoute(replay, false, err)
		return
	}
	op.settleRoute(replay, pending, result.Err)
}

func (op *initialACKSend) settleCaller(out *sipforge.SendContext) error {
	op.mu.Lock()
	err := op.routeErr
	if err == nil {
		out.Release()
	}
	op.callerSettled = true
	op.finishIfReadyLocked()
	return err
}

func (op *initialACKSend) settleRoute(replay *sipforge.InviteReplay, pending bool, err error) {
	op.mu.Lock()
	op.routeSettled, op.replay, op.routeErr = true, replay, err
	if !pending {
		op.writeSettled, op.writeErr = true, err
	}
	op.finishIfReadyLocked()
}

func (op *initialACKSend) complete(_ *sipforge.SendContext, result sipforge.TransportSendResult) {
	op.mu.Lock()
	op.writeSettled, op.writeErr = true, result.Err
	op.finishIfReadyLocked()
}

// finishIfReadyLocked releases mu and publishes completion outside it. Each
// input arrives once, so only the last input sees every part settled.
func (op *initialACKSend) finishIfReadyLocked() {
	ready := op.callerSettled && op.routeSettled && op.writeSettled
	replay, err := op.replay, op.writeErr
	op.mu.Unlock()
	if ready {
		op.finish(replay, err)
	}
}

func (op *initialACKSend) finish(replay *sipforge.InviteReplay, err error) {
	defer op.r.release(false)
	defer op.cancel()
	defer op.dialog.Release()
	defer op.preferred.Release()
	defer func() { op.byeFlow.Release() }()
	r, attempt := op.r, op.attempt
	r.mu.Lock()
	if r.client.attempt != attempt || r.state != Connecting {
		r.mu.Unlock()
		replay.Release()
		return
	}
	attempt.ackBusy = false
	attempt.ackCancel = nil
	count := attempt.ackRepeats
	attempt.ackRepeats = 0
	if err != nil {
		attempt.ackErr = err
		r.mu.Unlock()
		replay.Release()
		return
	}
	attempt.ackReplay = replay
	draft := attempt.ackDraft
	attempt.ackDraft = nil
	offer := r.pendingRemoteOffer
	r.pendingRemoteOffer, r.pendingAnswer, r.rejectAnswer = nil, nil, false
	if offer != nil {
		if !op.reject {
			r.setActiveDescriptionsLocked(op.answer, offer)
		}
		if !op.reject || !r.options.RecordingRole.Valid() {
			r.notifyExchangeLocked(ExchangeResult{Local: op.answer, Remote: offer})
		}
	}
	if activationErr := r.activateDialogEndLocked(op.byeFlow, op.tls); activationErr != nil {
		attempt.success.Err = errors.Join(attempt.success.Err, activationErr)
	}
	r.end.automatic = op.reject
	r.setStateLocked(Confirmed, attempt.success, nil)
	var recordingFailure error
	if r.options.RecordingRole.Valid() {
		recordingFailure = attempt.success.Err
	}
	r.mu.Unlock()
	draft.Release()
	r.flushNotifications()
	r.applyPendingPeerBYE()
	r.applyClientUpdateLoss()
	if op.reject {
		flow := op.byeFlow
		op.byeFlow = nil
		r.sendDialogBYE(op.dialog, flow, op.tls, 488, false, func(err error) {
			if recordingFailure != nil {
				err = errors.Join(recordingFailure, err)
			}
			r.disconnect(Cause{Code: 488, Err: err}, nil)
		})
	}
	for range count {
		if err := replay.Repeat(context.Background()); err != nil {
			break
		}
	}
}
