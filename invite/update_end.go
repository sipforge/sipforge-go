package invite

import (
	"context"
	"errors"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

type updateDialogLoss struct {
	key      sipforge.DialogKey
	cause    Cause
	response sipforge.MessageView
}

func (r *sessionRecord) failUpdateDialog(key sipforge.DialogKey, cause Cause, response sipforge.MessageView) {
	cause = defaultEndCause(cause, 408)
	r.mu.Lock()
	state := r.state
	current := r.dialog.Info().Key == key
	if state == Disconnected {
		r.mu.Unlock()
		return
	}
	if current && state == Confirmed {
		r.mu.Unlock()
		r.failReinviteDialog(cause, response)
		return
	}
	if r.role == sipforge.TransactionServer {
		r.mu.Unlock()
		if current {
			r.finishUpdateServerEarly(key, cause, response, true)
		}
		return
	}
	if current && state == Connecting {
		r.update.clientLoss = &updateDialogLoss{key: key, cause: cause, response: response}
		r.mu.Unlock()
		return
	}
	attempt := r.client.attempt
	if attempt == nil || r.updateLostEarlyLocked(key, r.cseq) {
		r.mu.Unlock()
		return
	}
	if r.update.lostEarly == nil {
		r.update.lostEarly = make(map[sipforge.DialogKey]uint32)
	}
	r.update.lostEarly[key] = r.cseq
	preferred, tls := attempt.transport.Retain(), attempt.tls
	r.mu.Unlock()

	dialog := r.service.endpoint.FindDialog(key)
	defer dialog.Release()
	if dialog.Info().State != sipforge.DialogEarly {
		preferred.Release()
		return
	}
	// The initial client INVITE continues to own other forks and any late
	// successful response on this branch.
	r.sendDialogBYE(dialog, preferred, tls, cause.Code, true, func(error) {})
}

func (r *sessionRecord) applyClientUpdateLoss() {
	r.mu.Lock()
	loss := r.update.clientLoss
	r.update.clientLoss = nil
	matched := loss != nil && loss.key == r.dialog.Info().Key && r.state == Confirmed
	r.mu.Unlock()
	if matched {
		r.failReinviteDialog(loss.cause, loss.response)
	}
}

func (r *sessionRecord) finishUpdateServerEarly(key sipforge.DialogKey, cause Cause, response sipforge.MessageView, retry bool) {
	r.mu.Lock()
	state := r.state
	if state == Disconnected || r.dialog.Info().Key != key {
		r.mu.Unlock()
		return
	}
	if state == Confirmed {
		r.mu.Unlock()
		r.failReinviteDialog(cause, response)
		return
	}
	dialog := r.dialog.Retain()
	r.end.localCause = cause
	if state != Connecting {
		r.update.serverLoss = &updateDialogLoss{key: key, cause: cause, response: response}
	}
	r.mu.Unlock()
	defer dialog.Release()

	var err error
	if state == Connecting {
		method, _ := sip.BorrowMethod([]byte("BYE"))
		out, prepareErr := dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
		err = prepareErr
		if err == nil {
			err = setInitialBYEReason(out, cause.Code)
		}
		if err == nil {
			err = r.submitSessionBYE(context.Background(), out, cause)
		}
		if err != nil {
			out.Release()
		}
	} else {
		out, prepareErr := (&Session{record: r}).PrepareResponse(480, "", nil)
		err = prepareErr
		if err == nil {
			ctx, cancel := r.service.dialogRejectionDeadline(nil)
			var pending bool
			_, pending, err = r.sendInitialServerResponse(ctx, out, nil)
			if err != nil || !pending {
				cancel()
			}
		}
		if err != nil {
			out.Release()
		}
	}
	if err == nil {
		return
	}
	if retry && (errors.Is(err, sipforge.ErrDialogState) || errors.Is(err, sipforge.ErrTransactionState) ||
		errors.Is(err, sipforge.ErrEndpointCapacity)) {
		_, scheduleErr := dialog.After(r.service.endpoint.TransactionTimers().T1, func() {
			if r.retain() {
				defer r.release(false)
				r.finishUpdateServerEarly(key, cause, response, false)
			}
		})
		if scheduleErr == nil {
			return
		}
		err = errors.Join(err, scheduleErr)
	}
	cause.Err = errors.Join(cause.Err, err)
	r.retireUpdateEarlyServer(cause)
}

func (r *sessionRecord) takeUpdateServerLossLocked(code int) *updateDialogLoss {
	loss := r.update.serverLoss
	r.update.serverLoss = nil
	if code != 480 || loss == nil || loss.key != r.dialog.Info().Key {
		return nil
	}
	return loss
}

func (r *sessionRecord) failUpdateServerRefusal(err error) {
	r.mu.Lock()
	loss := r.update.serverLoss
	r.update.serverLoss = nil
	state := r.state
	r.mu.Unlock()
	if loss == nil {
		return
	}
	loss.cause.Err = errors.Join(loss.cause.Err, err)
	if state == Connecting || state == Confirmed {
		r.finishUpdateServerEarly(loss.key, loss.cause, loss.response, false)
		return
	}
	r.retireUpdateEarlyServer(loss.cause)
}

func (r *sessionRecord) retireUpdateEarlyServer(cause Cause) {
	r.mu.Lock()
	tx := r.server.tx.Retain()
	r.update.serverLoss = nil
	r.mu.Unlock()
	defer tx.Release()
	_ = tx.RetirePendingInvite()
	r.disconnectServer(cause)
}
