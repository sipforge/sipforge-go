package invite

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

type serverReliablePRACK struct {
	invite     *serverReliableInvite
	borrow     *sipforge.Transaction
	tx         *sipforge.Transaction
	out        *sipforge.SendContext
	offer      *sdp.SessionDescription
	answer     *sdp.SessionDescription
	key        sipforge.DialogKey
	cseq       uint32
	cancel     context.CancelFunc
	stop       func() bool
	retry      func()
	retried    bool
	sending    bool
	mediaProof bool
}

type serverReliablePendingPRACK struct {
	borrow *sipforge.Transaction
	tx     *sipforge.Transaction
	in     *sipforge.ReceiveContext
}

func (prack *serverReliablePendingPRACK) release() {
	if prack != nil {
		prack.in.Release()
		prack.tx.Release()
	}
}

func (r *sessionRecord) rejectEarlyReliablePRACK(progress *serverReliableProgress) {
	if progress != nil && progress.early != nil {
		early := progress.early
		progress.early = nil
		r.sendReliablePRACKStatus(early.tx, early.borrow, early.in, 481)
		early.release()
	}
}

func (r *sessionRecord) claimReliablePRACK(dialog *sipforge.Dialog, in *sipforge.ReceiveContext) bool {
	key := dialog.Info().Key
	r.mu.Lock()
	defer r.mu.Unlock()
	return key == r.reliableServer.key && reliableMethod(in.Message().Method())
}

func (s *Service) receiveReliablePRACKFallback(in *sipforge.ReceiveContext) bool {
	if in.Transaction() != nil || !reliableMethod(in.Message().Method()) {
		return false
	}
	key, _, _ := invitationWireIdentity(in.Message(), true)
	seq, cseq, method, err := parseRAck(in.Message())
	if err != nil || method.Kind() != sip.MethodInvite {
		return false
	}
	r := s.sessionForWire(sessionKeyFor(key))
	if r == nil {
		return false
	}
	defer r.release(false)
	r.mu.Lock()
	_, _, matched := r.matchReliablePRACKLocked(key, seq, cseq)
	r.mu.Unlock()
	if !matched {
		return false
	}
	tx, err := s.endpoint.NewServerTransaction(in, func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
		r.receiveReliablePRACK(nil, tx, event)
	})
	if err != nil {
		return false
	}
	defer tx.Release()
	if err := tx.FeedRequest(in); err != nil {
		_ = tx.Terminate(0)
	}
	return true
}

func (r *sessionRecord) receiveReliablePRACK(_ *sipforge.Dialog, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	if !r.retain() {
		if event.Kind == sipforge.TransactionTransportFailure ||
			event.Kind == sipforge.TransactionReceive && event.Previous == sipforge.TransactionNull {
			retirePeerBYE(tx)
		}
		return
	}
	defer r.release(false)
	switch {
	case event.Kind == sipforge.TransactionReceive && event.Previous == sipforge.TransactionNull:
		r.handleReliablePRACK(tx, event.Receive, tx)
	case event.Kind == sipforge.TransactionTransmit && event.StatusCode >= 200:
		r.releaseReliablePRACKRejection(tx)
		r.settleReliablePRACK(tx, event.StatusCode < 300)
	case event.Kind == sipforge.TransactionTransportFailure:
		if event.StatusCode < 200 {
			r.releaseReliablePRACKRejection(tx)
			r.failReliablePRACKResponse(tx, tx, event.Err)
		}
	case event.State == sipforge.TransactionTerminated || event.State == sipforge.TransactionDestroyed:
		r.releaseReliablePRACKRejection(tx)
		r.settleReliablePRACK(tx, false)
	}
	r.reportTransaction(tx, event)
}

func (r *sessionRecord) matchReliablePRACKLocked(key sipforge.DialogKey, seq, cseq uint32) (*serverReliableInvite, *serverReliableProgress, bool) {
	if key.LocalTag == "" || key.RemoteTag == "" || key != r.reliableServer.key {
		return nil, nil, false
	}
	inv := r.reliableServer.invites[cseq]
	if inv == nil || inv.pending == nil || inv.pending.attempt.rseq != seq {
		return nil, nil, false
	}
	return inv, inv.pending, true
}

func (r *sessionRecord) handleReliablePRACK(tx *sipforge.Transaction, in *sipforge.ReceiveContext, borrow *sipforge.Transaction) {
	message := in.Message()
	seq, cseq, method, parseErr := parseRAck(message)
	if parseErr != nil {
		r.sendReliablePRACKStatus(tx, borrow, in, 400)
		return
	}
	key, requestSequence, _ := invitationWireIdentity(message, true)
	r.mu.Lock()
	inv, progress, matched := r.matchReliablePRACKLocked(key, seq, cseq)
	matched = matched && method.Kind() == sip.MethodInvite
	if matched && progress.deadline.IsZero() {
		inviteTx := r.reliableServerTxLocked(inv)
		if inviteTx != nil && inviteTx.InviteProvisionalAdmissionPending(seq) && progress.early == nil &&
			len(in.FrameBytes()) <= reliableServerQueueBytes {
			if owned, err := in.Clone(); err == nil {
				progress.early = &serverReliablePendingPRACK{borrow: borrow, tx: tx.Retain(), in: owned}
				r.mu.Unlock()
				return
			}
		}
		matched = false
	}
	matched = matched && in.ReceivedAt().Before(progress.deadline)
	r.mu.Unlock()
	if !matched {
		r.sendReliablePRACKStatus(tx, borrow, in, 481)
		return
	}

	description, err := InspectDescription(message)
	if err != nil {
		r.sendReliablePRACKStatus(tx, borrow, in, 488)
		return
	}
	if progress.responseOffer && (description == nil ||
		validateInitialAnswer(progress.attempt.description, description, r.options.RecordingRole.Peer()) != nil) {
		r.sendReliablePRACKStatus(tx, borrow, in, 488)
		return
	}
	out, err := r.service.endpoint.NewResponse(in, 200, "")
	if err != nil {
		retirePeerBYE(tx)
		return
	}

	r.mu.Lock()
	if inv.pending != progress {
		r.mu.Unlock()
		out.Release()
		r.sendReliablePRACKStatus(tx, borrow, in, 481)
		return
	}
	fresh := description != nil && !progress.responseOffer
	late := inv.final || r.state == Disconnected
	if fresh && (!progress.answersInvite || !late && r.reliableServer.prack != nil) {
		r.mu.Unlock()
		out.Release()
		r.sendReliablePRACKStatus(tx, borrow, in, 488)
		return
	}
	progress.acknowledged = true
	inv.pending = nil
	inv.last = progress.attempt.rseq
	if progress.responseOffer || progress.answersInvite {
		remote := progress.offer
		if progress.responseOffer {
			remote = description
		}
		r.commitReliableServerMediaLocked(inv, progress.attempt.description, remote)
	}
	if inv.mod == nil {
		if info := r.infoProgress[key]; info != nil {
			info.reliableReady = true
			r.kickTrickleQueueLocked()
		}
	}
	prack := &serverReliablePRACK{invite: inv, borrow: borrow, tx: tx.Retain(), out: out, key: key, cseq: requestSequence,
		mediaProof: progress.responseOffer || progress.answersInvite}
	ctx, cancel := context.WithTimeout(context.Background(), r.service.endpoint.TransactionTimers().TD)
	prack.cancel = cancel
	prack.stop = context.AfterFunc(ctx, func() { r.expireReliablePRACK(prack) })
	if r.reliableServer.responses == nil {
		r.reliableServer.responses = make(map[*sipforge.Transaction]*serverReliablePRACK)
	}
	r.retain()
	r.reliableServer.responses[borrow] = prack
	if fresh && !late {
		prack.offer = description
		r.reliableServer.prack = prack
		r.notifyOfferLocked(description, requestSequence)
	}
	r.mu.Unlock()
	progress.release()
	if !fresh || late {
		var answer *sdp.SessionDescription
		if fresh {
			answer = rejectingDescription(description)
		}
		if err := r.sendTrackedPRACKResponse(prack, answer); err != nil {
			r.failReliablePRACKResponse(tx, borrow, err)
		}
		r.drainReliableServer(inv)
		r.finishReliableServerInvite(inv)
	}
	r.flushNotifications()
}

func (r *sessionRecord) sendReliablePRACKStatus(tx, borrow *sipforge.Transaction, in *sipforge.ReceiveContext, code int) {
	out, err := r.service.endpoint.NewResponse(in, code, "")
	if err != nil {
		retireUnansweredRequest(tx)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.service.endpoint.TransactionTimers().TD)
	r.mu.Lock()
	if r.reliableServer.rejections[borrow] != nil || !r.retain() {
		r.mu.Unlock()
		cancel()
		out.Release()
		return
	}
	if r.reliableServer.rejections == nil {
		r.reliableServer.rejections = make(map[*sipforge.Transaction]context.CancelFunc)
	}
	r.reliableServer.rejections[borrow] = cancel
	r.mu.Unlock()
	result, pending, err := tx.SendResponse(ctx, out)
	if err != nil || !pending {
		r.releaseReliablePRACKRejection(borrow)
	}
	if err != nil {
		out.Release()
	}
	if err != nil || result.Err != nil {
		retireUnansweredRequest(tx)
	}
}

func (r *sessionRecord) releaseReliablePRACKRejection(tx *sipforge.Transaction) {
	r.mu.Lock()
	cancel := r.reliableServer.rejections[tx]
	delete(r.reliableServer.rejections, tx)
	r.mu.Unlock()
	if cancel != nil {
		cancel()
		r.release(false)
	}
}

func (r *sessionRecord) commitReliableServerMediaLocked(inv *serverReliableInvite, local, remote *sdp.SessionDescription) {
	if inv.final || local == nil || remote == nil {
		return
	}
	if inv.mod == nil {
		if !r.initialServerResponseAllowedLocked() {
			return
		}
	} else {
		mod := inv.mod
		if r.mod != mod || !r.canContinueReinviteLocked() {
			return
		}
		if !mod.server.executed {
			if mod.tx == nil || mod.tx.MarkInviteExecuted() != nil {
				return
			}
			mod.server.executed = true
		}
	}
	inv.media = true
	if clientDescriptionsEqual(local, r.localActive) && clientDescriptionsEqual(remote, r.remoteActive) {
		return
	}
	r.setActiveDescriptionsLocked(local, remote)
	r.notifyExchangeLocked(ExchangeResult{Local: local, Remote: remote})
}

func (r *sessionRecord) setReliableServerAnswer(staged *sdp.SessionDescription) (bool, error) {
	r.mu.Lock()
	prack := r.reliableServer.prack
	if prack == nil {
		r.mu.Unlock()
		return false, nil
	}
	if prack.sending || prack.retry != nil {
		r.mu.Unlock()
		return true, sipforge.ErrTransactionState
	}
	if err := validateAnswerShape(prack.offer, staged); err != nil {
		r.mu.Unlock()
		return true, err
	}
	r.mu.Unlock()
	err := r.sendTrackedPRACKResponse(prack, staged)
	if err != nil && r.retryTrackedPRACKResponse(prack, err) {
		return true, nil
	}
	return true, err
}

func (r *sessionRecord) sendTrackedPRACKResponse(prack *serverReliablePRACK, staged *sdp.SessionDescription) error {
	r.mu.Lock()
	if r.reliableServer.responses[prack.borrow] != prack || prack.sending || prack.retry != nil {
		r.mu.Unlock()
		return sipforge.ErrTransactionState
	}
	if staged != nil {
		answer, err := r.carryTrickledDescriptionLocked(prack.key, staged, false)
		if err != nil {
			r.mu.Unlock()
			return err
		}
		prack.answer = answer
	}
	tx, out, answer := prack.tx.Retain(), prack.out.Retain(), prack.answer
	prack.sending = true
	r.mu.Unlock()
	defer tx.Release()

	var err error
	if answer != nil {
		var body *sip.Body
		body, err = NewDescriptionBody(answer)
		if err == nil {
			err = out.Message().SetBody(body)
		}
	}
	if err == nil {
		_, _, err = tx.SendResponse(context.Background(), out)
	}
	if err != nil {
		out.Release()
		r.mu.Lock()
		if r.reliableServer.responses[prack.borrow] == prack {
			prack.sending = false
		}
		r.mu.Unlock()
	}
	return err
}

func (r *sessionRecord) reliablePRACKAnswerWireLocked(key sipforge.DialogKey, cseq uint32) (*sdp.SessionDescription, bool) {
	for _, prack := range r.reliableServer.responses {
		if prack.key == key && prack.cseq == cseq && prack.sending {
			return prack.answer, true
		}
	}
	return nil, false
}

func (r *sessionRecord) failReliablePRACKResponse(tx, borrow *sipforge.Transaction, err error) {
	r.mu.Lock()
	prack := r.reliableServer.responses[borrow]
	if prack != nil {
		prack.sending = false
	}
	r.mu.Unlock()
	if prack != nil && r.retryTrackedPRACKResponse(prack, err) {
		return
	}
	r.settleReliablePRACK(borrow, false)
	retirePeerBYE(tx)
}

func (r *sessionRecord) retryTrackedPRACKResponse(prack *serverReliablePRACK, err error) bool {
	if !errors.Is(err, sipforge.ErrTransactionState) && !errors.Is(err, sipforge.ErrEndpointCapacity) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.reliableServer.responses[prack.borrow] != prack || prack.sending || prack.retried {
		return false
	}
	prack.retried = true
	timer := time.AfterFunc(r.service.endpoint.TransactionTimers().T1, func() {
		r.mu.Lock()
		if r.reliableServer.responses[prack.borrow] != prack {
			r.mu.Unlock()
			return
		}
		prack.retry = nil
		tx := prack.tx.Retain()
		r.mu.Unlock()
		defer tx.Release()
		if err := r.sendTrackedPRACKResponse(prack, nil); err != nil {
			r.settleReliablePRACK(prack.borrow, false)
			retirePeerBYE(tx)
		}
	})
	prack.retry = func() { timer.Stop() }
	return true
}

func (r *sessionRecord) expireReliablePRACK(prack *serverReliablePRACK) {
	r.mu.Lock()
	if r.reliableServer.responses[prack.borrow] != prack {
		r.mu.Unlock()
		return
	}
	tx := prack.tx.Retain()
	r.mu.Unlock()
	defer tx.Release()
	retirePeerBYE(tx)
}

func (r *sessionRecord) settleReliablePRACK(tx *sipforge.Transaction, success bool) {
	r.mu.Lock()
	prack := r.reliableServer.responses[tx]
	if prack == nil {
		r.mu.Unlock()
		return
	}
	delete(r.reliableServer.responses, tx)
	if r.reliableServer.prack == prack {
		r.reliableServer.prack = nil
	}
	inv := prack.invite
	if success && prack.offer != nil {
		r.commitReliableServerMediaLocked(inv, prack.answer, prack.offer)
	} else if !success && prack.offer != nil && !inv.final {
		r.notifyExchangeLocked(ExchangeResult{Err: fmt.Errorf("%w: PRACK offer was not answered", ErrInvalidDescription)})
	}
	if success && prack.mediaProof && inv.media {
		r.markUpdatePRACKLocked(prack.key, inv.cseq)
	}
	r.mu.Unlock()
	prack.release()
	defer r.release(false)
	r.drainReliableServer(inv)
	r.finishReliableServerInvite(inv)
	r.flushNotifications()
}

func (prack *serverReliablePRACK) release() {
	if prack != nil {
		prack.stop()
		prack.cancel()
		if prack.retry != nil {
			prack.retry()
		}
		prack.out.Release()
		prack.tx.Release()
	}
}

func (r *sessionRecord) discardReliableServerProgress() {
	r.mu.Lock()
	server := r.reliableServer
	r.reliableServer = reliableServerState{}
	var progress []*serverReliableProgress
	var queued []*serverReliableDraft
	for _, inv := range server.invites {
		if inv.pending != nil {
			progress = append(progress, inv.pending)
			inv.pending = nil
		}
		queued = append(queued, inv.queue...)
		if inv.stopDrain != nil {
			inv.stopDrain()
			inv.stopDrain = nil
		}
		if inv.stopTimeout != nil {
			inv.stopTimeout()
			inv.stopTimeout = nil
		}
		inv.queue, inv.draining, inv.final = nil, nil, true
	}
	r.mu.Unlock()
	server.usage.Release()
	for _, cancel := range server.rejections {
		cancel()
		r.release(false)
	}
	for _, prack := range server.responses {
		prack.release()
		r.release(false)
	}
	releaseReliableServerQueue(queued)
	for _, item := range progress {
		item.release()
	}
	for range server.invites {
		r.release(false)
	}
}
