package invite

import (
	"context"
	"errors"
	"time"

	"github.com/sipforge/sipforge-go"
)

func (r *sessionRecord) startServerUpdateDeadlineLocked(update *serverUpdate) {
	ctx, cancel := context.WithTimeout(context.Background(), r.service.endpoint.TransactionTimers().TD)
	update.deadline = cancel
	update.stopDeadline = context.AfterFunc(ctx, func() {
		r.mu.Lock()
		active := r.update.serverTransactions[update.borrow] == update && update.tx != nil
		if active && update.forceCode == 0 {
			update.forceCode = 504
		}
		r.mu.Unlock()
		if active {
			r.sendForcedServerUpdate(update)
		}
	})
}

func (r *sessionRecord) endPendingServerUpdate() {
	r.mu.Lock()
	update := r.update.incoming
	if update != nil && update.forceCode == 0 {
		update.forceCode = 487
	}
	r.mu.Unlock()
	if update != nil {
		r.sendForcedServerUpdate(update)
	}
}

// Settle an UPDATE on a superseded early branch with its own transaction;
// the current branch can immediately accept a different UPDATE. Call
// outside the session mutex after switching the selected dialog.
func (r *sessionRecord) endSupersededServerUpdate(key sipforge.DialogKey) {
	r.mu.Lock()
	update := r.update.incoming
	if update == nil || update.key != key {
		r.mu.Unlock()
		return
	}
	r.update.incoming = nil
	if update.forceCode == 0 {
		update.forceCode = 487
	}
	r.mu.Unlock()
	r.sendForcedServerUpdate(update)
}

func (r *sessionRecord) sendForcedServerUpdate(update *serverUpdate) {
	r.mu.Lock()
	code := update.forceCode
	ready := r.update.serverTransactions[update.borrow] == update && update.ready && update.tx != nil &&
		update.refusal == 0 && code != 0 && update.submission == nil && update.forceRetry == nil
	r.mu.Unlock()
	if !ready {
		return
	}
	out, err := r.prepareServerUpdate(update, code, "", nil, true)
	if err == nil {
		err = r.submitServerUpdate(context.Background(), update, out, true)
	}
	if err != nil {
		out.Release()
		r.failForcedServerUpdate(update, err)
	}
}

func (r *sessionRecord) failForcedServerUpdate(update *serverUpdate, err error) {
	retryable := errors.Is(err, sipforge.ErrTransactionState) || errors.Is(err, sipforge.ErrEndpointCapacity)
	r.mu.Lock()
	if update.submission != nil || update.forceRetry != nil || update.tx == nil || !update.ready {
		r.mu.Unlock()
		return
	}
	if !update.forceRetried && retryable {
		update.forceRetried = true
		delay := r.service.endpoint.TransactionTimers().T1
		update.forceRetry, _ = r.dialog.After(delay, func() {
			r.mu.Lock()
			update.forceRetry = nil
			r.mu.Unlock()
			r.sendForcedServerUpdate(update)
		})
		if update.forceRetry != nil {
			r.mu.Unlock()
			return
		}
	}
	r.mu.Unlock()
	r.retirePendingServerUpdate(update)
}

func (r *sessionRecord) failServerUpdateResponse(update *serverUpdate, event sipforge.TransactionEvent) {
	r.mu.Lock()
	attempt := update.submission
	if attempt != nil && event.AttemptedStatusCode == attempt.code {
		update.submission = nil
	} else {
		attempt = nil
	}
	forced := update.forceCode
	refused := update.refusal != 0
	r.mu.Unlock()
	if attempt == nil {
		return
	}
	attempt.cancel()
	switch {
	case refused:
		r.retirePendingServerUpdate(update)
	case forced == attempt.code:
		r.failForcedServerUpdate(update, event.Err)
	case forced != 0:
		r.sendForcedServerUpdate(update)
	case attempt.automatic:
		r.retryAutomaticServerUpdate(update, event.Err)
	}
}

func (r *sessionRecord) settleServerUpdate(update *serverUpdate, code int, at time.Time, transmitted bool) error {
	r.mu.Lock()
	attempt := update.submission
	request := update.request
	recording := update.recording
	deadline, stop, retry, forceRetry := update.deadline, update.stopDeadline, update.retry, update.forceRetry
	update.submission, update.request, update.deadline, update.stopDeadline, update.retry, update.forceRetry = nil, nil, nil, nil, nil, nil
	update.recording, update.recordingMedia = nil, recordingUpdateMedia{}
	update.ready = false
	settledOffer := false
	var timerErr error
	if r.update.incoming == update {
		r.update.incoming = nil
		settledOffer = update.offer != nil
		if transmitted && code >= 200 && code < 300 && attempt != nil &&
			update.key == r.dialog.Info().Key && r.acceptIncomingUpdateLocked(r.dialog) {
			timerErr = r.serverTimerSuccessLocked(update.key, update.timerRequest, attempt.timer, at, false)
			if update.offer != nil && attempt.description != nil {
				r.setActiveDescriptionsLocked(attempt.description, update.offer)
				r.notifyExchangeLocked(ExchangeResult{Local: r.localActive, Remote: r.remoteActive})
				r.queueRecordingUpdateLocked(recording)
			}
		}
	}
	r.mu.Unlock()
	if attempt != nil {
		attempt.cancel()
	}
	if stop != nil {
		stop()
		deadline()
	}
	if retry != nil {
		retry()
	}
	if forceRetry != nil {
		forceRetry()
	}
	request.Release()
	r.flushNotifications()
	if settledOffer {
		r.resumeServerReinviteAfterUpdate()
	}
	return timerErr
}

func (r *sessionRecord) retirePendingServerUpdate(update *serverUpdate) {
	r.mu.Lock()
	tx := update.tx.Retain()
	r.mu.Unlock()
	if tx != nil {
		defer tx.Release()
		retireUpdate(tx)
	}
}

func (r *sessionRecord) retireServerUpdate(update *serverUpdate) {
	r.mu.Lock()
	if r.update.serverTransactions[update.borrow] != update {
		r.mu.Unlock()
		return
	}
	delete(r.update.serverTransactions, update.borrow)
	tx := update.tx
	update.tx = nil
	r.mu.Unlock()
	// Retirement skips timer negotiation.
	_ = r.settleServerUpdate(update, 0, time.Time{}, false)
	tx.Release()
	r.release(false)
}

func (r *sessionRecord) discardServerUpdates() {
	r.mu.Lock()
	var updates []*serverUpdate
	for _, update := range r.update.serverTransactions {
		updates = append(updates, update)
	}
	r.mu.Unlock()
	for _, update := range updates {
		r.retireServerUpdate(update)
	}
}
