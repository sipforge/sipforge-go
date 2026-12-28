package invite

import (
	"context"
	"errors"

	"github.com/sipforge/sipforge-go"
)

type clientCancellationPhase uint8

const (
	cancellationDeferred clientCancellationPhase = iota
	cancellationSubmitting
	cancellationSubmitted
)

// The session mutex protects the initial attempt's cancellation and any
// INVITE outcome that arrives while CANCEL admission is still in progress.
type clientCancellation struct {
	cause    Cause
	phase    clientCancellationPhase
	deferred bool
	terminal *clientCancellationOutcome
}

type clientCancellationOutcome struct {
	cause    Cause
	response sipforge.MessageView
}

func (r *sessionRecord) prepareClientCancellation(cause Cause) (*sipforge.SendContext, error) {
	r.mu.Lock()
	attempt := r.client.attempt
	if !r.canCancelClientInviteLocked(attempt) || attempt.cancellation != nil {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	switch attempt.tx.Info().State {
	case sipforge.TransactionCalling:
		attempt.cancellation = &clientCancellation{cause: cause, phase: cancellationDeferred, deferred: true}
		r.mu.Unlock()
		return nil, nil
	case sipforge.TransactionProceeding:
		tx := attempt.tx.Retain()
		r.mu.Unlock()
		defer tx.Release()
		return tx.PrepareCancel()
	default:
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
}

func (r *sessionRecord) canCancelClientInviteLocked(attempt *initialClientAttempt) bool {
	return r.role == sipforge.TransactionClient && (r.state == Calling || r.state == Early) &&
		attempt != nil && attempt.tx != nil
}

func (r *sessionRecord) submitClientCancellation(ctx context.Context, out *sipforge.SendContext, cause Cause) error {
	if ctx == nil || out.Message() == nil {
		return sipforge.ErrInvalidTransaction
	}
	r.mu.Lock()
	attempt := r.client.attempt
	if !r.canCancelClientInviteLocked(attempt) || attempt.cancellation != nil || attempt.tx.Info().State != sipforge.TransactionProceeding {
		r.mu.Unlock()
		return sipforge.ErrDialogState
	}
	pending := &clientCancellation{cause: cause, phase: cancellationSubmitting}
	attempt.cancellation = pending
	tx := attempt.tx.Retain()
	r.mu.Unlock()
	defer tx.Release()
	return r.startClientCancellation(ctx, tx, out, attempt, pending)
}

func (r *sessionRecord) sendDeferredClientCancellation(attempt *initialClientAttempt) {
	r.mu.Lock()
	if r.client.attempt != attempt || !r.canCancelClientInviteLocked(attempt) ||
		attempt.cancellation == nil || attempt.cancellation.phase != cancellationDeferred {
		r.mu.Unlock()
		return
	}
	pending := attempt.cancellation
	pending.phase = cancellationSubmitting
	tx := attempt.tx.Retain()
	r.mu.Unlock()
	defer tx.Release()
	out, err := tx.PrepareCancel()
	if err != nil {
		r.settleClientCancellation(attempt, pending, err)
		return
	}
	if err := r.startClientCancellation(context.Background(), tx, out, attempt, pending); err != nil {
		out.Release()
	}
}

func (r *sessionRecord) startClientCancellation(ctx context.Context, tx *sipforge.Transaction, out *sipforge.SendContext, attempt *initialClientAttempt, pending *clientCancellation) error {
	if !r.retain() {
		r.settleClientCancellation(attempt, pending, sipforge.ErrDialogState)
		return sipforge.ErrDialogState
	}
	parent := tx.Retain()
	ctx, cancel := context.WithTimeout(ctx, r.service.endpoint.TransactionTimers().TD)
	child, err := tx.StartCancel(ctx, out, sipforge.TransactionClientOptions{}, func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
		switch event.State {
		case sipforge.TransactionCompleted, sipforge.TransactionTerminated:
			cancel()
		case sipforge.TransactionDestroyed:
			defer r.release(false)
			defer parent.Release()
		}
		if event.State == sipforge.TransactionTerminated && event.Kind == sipforge.TransactionTransportFailure && !parent.CancelDelivered() {
			r.settleClientCancellation(attempt, pending, event.Err)
		}
		r.reportTransaction(tx, event)
	})
	if err != nil {
		cancel()
		parent.Release()
		r.settleClientCancellation(attempt, pending, err)
		r.release(false)
		return err
	}
	child.Release()
	r.settleClientCancellation(attempt, pending, nil)
	return nil
}

func (r *sessionRecord) settleClientCancellation(attempt *initialClientAttempt, pending *clientCancellation, err error) {
	r.mu.Lock()
	if attempt.cancellation != pending {
		r.mu.Unlock()
		return
	}
	admitted := err == nil
	if admitted {
		pending.phase = cancellationSubmitted
		r.end.localCause = Cause{}
	} else {
		attempt.cancellation = nil
		if pending.deferred {
			failed := pending.cause
			failed.Err = errors.Join(failed.Err, err)
			r.end.localCause = failed
		}
	}
	terminal := pending.terminal
	if terminal != nil {
		r.finishClientInvitationLocked(attempt, terminal.cause, terminal.response, admitted)
	}
	r.mu.Unlock()
	if terminal != nil {
		r.flushClientTermination()
	}
}

func (r *sessionRecord) clearClientCancelLocked(attempt *initialClientAttempt) {
	attempt.cancellation = nil
}

func (r *sessionRecord) flushClientTermination() {
	r.mu.Lock()
	disconnected := r.state == Disconnected
	r.mu.Unlock()
	if disconnected {
		r.releaseEstablishedEnd()
	}
	r.flushNotifications()
}

func (r *sessionRecord) finishClientInvitationLocked(attempt *initialClientAttempt, cause Cause, response sipforge.MessageView, canceled bool) {
	if r.state != Calling && r.state != Early {
		return
	}
	if pending := attempt.cancellation; pending != nil && canceled {
		switch pending.phase {
		case cancellationSubmitting:
			pending.terminal = &clientCancellationOutcome{cause: cause, response: response}
			return
		case cancellationSubmitted:
			r.end.localCause, r.end.status = pending.cause, cause.Code
		}
	}
	r.clearClientCancelLocked(attempt)
	r.setStateLocked(Disconnected, cause, response)
}
