package invite

import (
	"context"
	"errors"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func receivedInviteSuccess(event sipforge.TransactionEvent) bool {
	return event.Kind == sipforge.TransactionReceive && event.State == sipforge.TransactionAccepted &&
		event.Receive != nil && event.Err == nil && event.StatusCode >= 200 && event.StatusCode < 300
}

func (r *sessionRecord) writeClientTimerFields(message *sip.Message, fields timerFields) error {
	if r.options.SessionTimer.Policy == SessionTimerDisabled {
		return nil
	}
	return writeTimerFields(message, fields)
}

func (r *sessionRecord) retryInitialTimerInterval(previous *initialClientAttempt, response sipforge.MessageView) (bool, error) {
	feedback, err := parseTimerFields(response)
	if err != nil || feedback.minimum <= previous.timer.interval || feedback.interval != 0 {
		return false, nil
	}
	r.mu.Lock()
	if !r.canCorrectInitialTimerLocked(previous) || !r.retain() {
		r.mu.Unlock()
		return false, nil
	}
	r.client.intervalRetried = true
	r.timer.initialMinimum = max(r.timer.initialMinimum, feedback.minimum)
	prior, transport := r.dialog.Retain(), previous.transport.Retain()
	timer := previous.timer
	timer.minimum = max(timer.minimum, feedback.minimum)
	timer.interval = max(timer.interval, timer.minimum)
	template, options, peer := previous.timerTemplate, previous.timerOptions, previous.timerPeer
	r.mu.Unlock()
	defer r.release(false)
	defer prior.Release()
	defer transport.Release()

	dialog, out, err := prior.PrepareIntervalRetryInvite(template)
	if err != nil {
		return false, err
	}
	defer dialog.Release()
	owned := out
	defer func() { owned.Release() }()
	if err := writeTimerFields(out.Message(), timer); err != nil {
		return false, err
	}
	trickle, err := parseTrickleWire(out.Message())
	if err != nil {
		return false, err
	}
	template, err = out.CloneLogicalRequest()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.service.endpoint.TransactionTimers().TD)
	next := &initialClientAttempt{
		offer: previous.offer, transport: transport.Retain(), tls: previous.tls,
		timer: timer, timerTemplate: template, timerOptions: options, timerPeer: peer, timerRetry: true, timerWriteStop: cancel,
		trickle: trickleInviteState{sent: trickle}, recording: previous.recording,
	}
	tx, err := dialog.NewInviteTransaction(out, func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
		r.clientInviteEvent(next, tx, event)
	})
	if err != nil {
		next.release()
		return false, err
	}
	defer tx.Release()
	old, err := r.installInitialTimerRetry(previous, next, dialog, tx)
	if err != nil {
		_ = tx.Terminate(0)
		next.release()
		return false, err
	}
	defer old.release()
	_, pending, err := tx.SendInvite(ctx, out, transport, peer, options.InviteClientOptions)
	if err != nil || !pending {
		cancel()
	}
	if err == nil {
		owned = nil
		return true, nil
	}
	if r.rejectInitialTimerRetry(previous, next, old, tx, err) {
		return true, nil
	}
	return false, err
}

func (r *sessionRecord) canCorrectInitialTimerLocked(attempt *initialClientAttempt) bool {
	return r.client.attempt == attempt && !r.client.intervalRetried && attempt.timer.supported &&
		attempt.timer.interval != 0 && attempt.timerTemplate != nil && attempt.cancellation == nil &&
		(r.state == Calling || r.state == Early) && !r.timer.stopped
}

func (r *sessionRecord) installInitialTimerRetry(previous, next *initialClientAttempt, dialog *sipforge.Dialog, tx *sipforge.Transaction) (*previousRedirectDialog, error) {
	r.mu.Lock()
	if r.client.attempt != previous || previous.cancellation != nil || (r.state != Calling && r.state != Early) ||
		r.timer.stopped || !r.retain() {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	old := &previousRedirectDialog{dialog: r.dialog, usage: r.end.usage, updateUsage: r.update.usage, cseq: r.cseq}
	r.end.usage, r.update.usage = nil, nil
	err := r.reserveDialogEndLocked(dialog)
	if err == nil {
		err = r.rebindSessionKeyLocked(sessionKeyFor(dialog.Info().Key))
	}
	if err != nil {
		failedUsage, failedUpdate := r.end.usage, r.update.usage
		r.end.usage, r.update.usage = old.usage, old.updateUsage
		r.mu.Unlock()
		failedUsage.Release()
		failedUpdate.Release()
		r.release(false)
		return nil, err
	}
	if redirect := r.client.redirect; redirect != nil {
		old.template, redirect.template = redirect.template, next.timerTemplate
	}
	currentUpdate, previousUpdate := r.detachClientUpdatesLocked()
	serverUpdate := r.update.incoming
	r.update.incoming = nil
	if serverUpdate != nil && serverUpdate.forceCode == 0 {
		serverUpdate.forceCode = 487
	}
	r.update.earlyPRACK, r.update.lostEarly = nil, nil
	r.resetSessionTimerBranchLocked()
	r.releaseInfoProgressLocked()
	previous.timerReplaced = true
	next.tx = tx.Retain()
	r.client.attempt, r.dialog, r.cseq = next, dialog.Retain(), tx.Info().CSeq
	r.mu.Unlock()
	cancelClientUpdates(currentUpdate, previousUpdate)
	if serverUpdate != nil {
		r.sendForcedServerUpdate(serverUpdate)
	}
	return old, nil
}

func (r *sessionRecord) rejectInitialTimerRetry(previous, next *initialClientAttempt, old *previousRedirectDialog, tx *sipforge.Transaction, sendErr error) bool {
	r.mu.Lock()
	if r.client.attempt != next {
		r.mu.Unlock()
		_ = tx.Terminate(0)
		return true
	}
	err := r.rebindSessionKeyLocked(sessionKeyFor(old.dialog.Info().Key))
	if err != nil {
		r.setStateLocked(Disconnected, Cause{Code: 422, Err: errors.Join(sendErr, err)}, nil)
		r.mu.Unlock()
		_ = tx.Terminate(0)
		r.flushClientTermination()
		return true
	}
	failedDialog, failedUsage, failedUpdate := r.dialog, r.end.usage, r.update.usage
	r.dialog, r.end.usage, r.update.usage, r.cseq = old.dialog, old.usage, old.updateUsage, old.cseq
	old.dialog, old.usage, old.updateUsage = nil, nil, nil
	if redirect := r.client.redirect; redirect != nil {
		redirect.template = old.template
	}
	r.client.attempt = previous
	previous.timerReplaced = false
	r.mu.Unlock()
	failedUsage.Release()
	failedUpdate.Release()
	failedDialog.Release()
	_ = tx.Terminate(0)
	next.release()
	r.release(false)
	return false
}

func (r *sessionRecord) learnClientTimerFeedbackLocked(key sipforge.DialogKey, sent timerFields, response sipforge.MessageView) time.Duration {
	if !sent.supported || key != r.dialog.Info().Key {
		return 0
	}
	fields, err := parseTimerFields(response)
	if err != nil || fields.interval != 0 || fields.minimum == 0 {
		return 0
	}
	r.learnTimerMinimumLocked(key, fields.minimum)
	return fields.minimum
}
