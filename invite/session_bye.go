package invite

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// These fields are protected by the session mutex. The established reference
// and the initial INVITE reference have independent lifetimes.
type sessionEndState struct {
	usage              *sipforge.DialogUsage
	flow               *sipforge.Transport
	tls                *sipforge.TLSClientPolicy
	referenceHost      string
	localCause         Cause
	status             int
	participationEnded bool
	automatic          bool
	bye                *queuedSessionBYE
	peerReplies        map[sipforge.TransactionKey]context.CancelFunc
	pendingPeer        *Cause
}

type queuedSessionBYE struct {
	out      *sipforge.SendContext
	ctx      context.Context
	cancel   context.CancelFunc
	stop     func() bool
	cause    Cause
	deferred bool
	launched bool
	admitted bool
	loss     *reinviteDialogLoss
}

func (r *sessionRecord) reserveDialogEndLocked(dialog *sipforge.Dialog) error {
	if r.end.usage != nil && dialog.Info().Key == r.dialog.Info().Key {
		return r.reserveUpdateUsageLocked(dialog)
	}
	usage, err := dialog.AddUsage(sipforge.DialogUsageOptions{
		Methods:       []sip.MethodKind{sip.MethodBye, sip.MethodInvite},
		ConfirmedOnly: true,
		Receive:       r.claimEstablishedRequest,
		OnTransaction: r.receiveEstablishedRequest,
		ObserveACK:    r.observeReinviteACK,
	})
	if err != nil {
		return err
	}
	if err := r.reserveUpdateUsageLocked(dialog); err != nil {
		usage.Release()
		return err
	}
	r.end.usage.Release()
	r.end.usage = usage
	return nil
}

func (r *sessionRecord) claimEstablishedRequest(dialog *sipforge.Dialog, in *sipforge.ReceiveContext) bool {
	if in.Message().Method().Kind() == sip.MethodInvite {
		return r.claimReinvite(dialog, in)
	}
	return r.claimPeerBYE(dialog, in)
}

func (r *sessionRecord) receiveEstablishedRequest(dialog *sipforge.Dialog, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	if tx.Info().Method.Kind() == sip.MethodInvite {
		r.receiveReinvite(dialog, tx, event)
		return
	}
	r.receivePeerBYE(dialog, tx, event)
}

func (r *sessionRecord) activateDialogEndLocked(preferred *sipforge.Transport, tls *sipforge.TLSClientPolicy) error {
	if r.end.usage == nil {
		return sipforge.ErrDialogState
	}
	s := r.service
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return sipforge.ErrEndpointClosed
	}
	if !r.established {
		r.established = true
		r.refs++
	}
	s.mu.Unlock()
	r.end.flow.Release()
	r.end.flow, r.end.tls = preferred.Retain(), tls
	r.end.referenceHost = dialogReferenceHost(r.dialog.Info())
	return nil
}

func (r *sessionRecord) releaseEstablishedEnd() {
	r.mu.Lock()
	usage, updateUsage, flow, bye := r.end.usage, r.update.usage, r.end.flow, r.end.bye
	r.end.usage, r.end.flow, r.end.bye = nil, nil, nil
	r.update.usage = nil
	var out *sipforge.SendContext
	if bye != nil {
		out, bye.out = bye.out, nil
	}
	r.mu.Unlock()

	if bye != nil {
		bye.cancel()
	}
	r.discardClientReinvites()
	r.discardClientUpdates()
	out.Release()
	usage.Release()
	updateUsage.Release()
	flow.Release()

	s := r.service
	s.mu.Lock()
	owned := r.established
	r.established = false
	s.mu.Unlock()
	if owned {
		r.release(false)
	}
}

func (r *sessionRecord) submitSessionBYE(ctx context.Context, out *sipforge.SendContext, cause Cause) error {
	ctx, cancel := context.WithCancel(ctx)
	queued := &queuedSessionBYE{out: out.Retain(), ctx: ctx, cancel: cancel, cause: cause}
	r.mu.Lock()
	deferUntilACK := r.role == sipforge.TransactionServer && r.state == Connecting && !r.server.timingOut
	if r.end.bye != nil || r.end.automatic || r.end.participationEnded || r.end.pendingPeer != nil ||
		(r.state != Confirmed && !deferUntilACK) {
		r.mu.Unlock()
		queued.out.Release()
		cancel()
		return sipforge.ErrDialogState
	}
	r.end.bye = queued
	r.cancelReinviteRetryLocked()
	r.cancelUpdateRetryLocked()
	if deferUntilACK {
		queued.deferred = true
		queued.stop = context.AfterFunc(ctx, func() { r.cancelDeferredBYE(queued) })
		r.mu.Unlock()
		out.Release()
		return nil
	}
	r.takeQueuedBYELocked()
	r.mu.Unlock()
	if err := r.launchQueuedBYE(queued, false); err != nil {
		return err
	}
	out.Release()
	return nil
}

func (r *sessionRecord) takeQueuedBYELocked() *queuedSessionBYE {
	queued := r.end.bye
	if queued == nil || queued.launched {
		return nil
	}
	queued.launched = true
	if queued.stop != nil {
		queued.stop()
	}
	return queued
}

func (r *sessionRecord) cancelDeferredBYE(queued *queuedSessionBYE) {
	r.mu.Lock()
	if r.end.bye != queued || queued.launched {
		r.mu.Unlock()
		return
	}
	r.end.bye = nil
	out := queued.out
	queued.out = nil
	cause := queued.cause
	cause.Err = errors.Join(cause.Err, context.Cause(queued.ctx))
	r.end.localCause = cause
	r.mu.Unlock()
	out.Release()
}

func (r *sessionRecord) launchQueuedBYE(queued *queuedSessionBYE, timeout bool) error {
	if !r.retain() {
		return sipforge.ErrDialogState
	}
	r.mu.Lock()
	if r.end.bye != queued || queued.out == nil {
		r.mu.Unlock()
		r.release(false)
		return sipforge.ErrDialogState
	}
	out := queued.out
	queued.out = nil
	dialog, preferred, tls := r.dialog.Retain(), r.end.flow.Retain(), r.end.tls
	r.mu.Unlock()

	clean := func() {
		dialog.Release()
		preferred.Release()
		r.release(false)
	}
	if timeout {
		if queued.ctx.Err() != nil {
			// A canceled draft loses its edits. The peer still needs the
			// protocol-mandated timeout BYE on the current dialog.
			out.Release()
			method, _ := sip.BorrowMethod([]byte("BYE"))
			var err error
			out, err = dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
			if err != nil {
				r.failSessionBYE(queued, err, true, true)
				clean()
				return err
			}
		}
		if err := replaceBYEReason(out); err != nil {
			out.Release()
			r.failSessionBYE(queued, err, true, true)
			clean()
			return err
		}
	}
	parent := queued.ctx
	if timeout {
		parent = context.WithoutCancel(queued.ctx)
	}
	ctx, cancel := context.WithTimeout(parent, r.service.endpoint.TransactionTimers().TD)
	var dispatch struct {
		sync.Mutex
		returned bool
		err      error
	}
	err := r.locateModificationRequest(ctx, out, preferred, tls, func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
		defer clean()
		r.mu.Lock()
		active := r.end.bye == queued && r.state != Disconnected
		r.mu.Unlock()
		if err == nil && !active {
			err = sipforge.ErrDialogState
		}
		if err == nil {
			message := out.Message()
			if !message.IsRequest() || message.Method().Kind() != sip.MethodBye {
				err = sipforge.ErrInvalidTransaction
			} else {
				var tx *sipforge.Transaction
				tx, err = dialog.SendRequest(ctx, out, sipforge.DialogSendOptions{Transport: transport, Peer: peer},
					func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
						r.localBYEEvent(queued, tx, event, timeout)
					})
				if err == nil {
					tx.Release()
					// Terminal settlement cancels the parent, including
					// when the initial write completed asynchronously.
					return
				}
			}
		}
		cancel()
		out.Release()
		dispatch.Lock()
		dispatch.err = err
		returned := dispatch.returned
		dispatch.Unlock()
		if returned {
			r.failSessionBYE(queued, err, timeout, true)
		}
	})
	if err != nil {
		cancel()
		out.Release()
		clean()
	} else {
		dispatch.Lock()
		err, dispatch.returned = dispatch.err, true
		dispatch.Unlock()
	}
	if err != nil {
		r.failSessionBYE(queued, err, timeout, queued.deferred || timeout)
	}
	return err
}

func replaceBYEReason(out *sipforge.SendContext) error {
	message := out.Message()
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if strings.EqualFold(string(row.WireName()), "Reason") {
			reason, err := sip.NewGenericHeader([]byte("Reason"), []byte("SIP;cause=408"))
			if err != nil {
				return err
			}
			return message.ReplaceHeader(i, reason)
		}
	}
	return setInitialBYEReason(out, 408)
}

func timeoutEndCause(err error) Cause {
	if err == nil || errors.Is(err, sipforge.ErrTransactionTimeout) {
		err = sipforge.ErrTransactionTimeout
	} else {
		err = errors.Join(sipforge.ErrTransactionTimeout, err)
	}
	return Cause{Code: 408, Reason: sip.DefaultReasonPhrase(408), Err: err}
}

func (r *sessionRecord) localBYEEvent(queued *queuedSessionBYE, tx *sipforge.Transaction, event sipforge.TransactionEvent, timeout bool) {
	if !r.retain() {
		return
	}
	defer r.release(false)
	r.mu.Lock()
	active := r.end.bye == queued && r.state != Disconnected
	admitted := active && event.Kind == sipforge.TransactionTransmit && event.State == sipforge.TransactionCalling
	if admitted {
		queued.admitted = true
		r.end.participationEnded = true
		if queued.loss == nil {
			r.end.localCause = queued.cause
		}
	}
	terminal := active && (event.State == sipforge.TransactionCompleted || event.State == sipforge.TransactionTerminated)
	if terminal {
		cause := queued.cause
		response := snapshotSessionResponse(event.Receive)
		switch {
		case queued.loss != nil:
			cause, response = queued.loss.cause, queued.loss.response
			cause.Err = errors.Join(cause.Err, event.Err)
		case timeout:
			cause = timeoutEndCause(event.Err)
		case event.Err != nil:
			cause.Err = errors.Join(cause.Err, event.Err)
		}
		r.end.status = event.StatusCode
		r.setStateLocked(Disconnected, cause, response)
	}
	r.mu.Unlock()
	if admitted {
		r.discardClientReinvites()
		r.endPendingServerReinvite()
		r.endPendingServerUpdate()
	}
	r.reportTransaction(tx, event)
	if terminal {
		r.finishDialogEnd(timeout)
	}
}

func (r *sessionRecord) failSessionBYE(queued *queuedSessionBYE, err error, timeout, accepted bool) {
	r.mu.Lock()
	if r.end.bye != queued || queued.admitted {
		r.mu.Unlock()
		return
	}
	r.end.bye = nil
	out := queued.out
	queued.out = nil
	loss := queued.loss
	if loss != nil {
		loss.cause.Err = errors.Join(loss.cause.Err, err)
	} else if timeout {
		r.setStateLocked(Disconnected, timeoutEndCause(err), nil)
	} else if accepted {
		cause := queued.cause
		cause.Err = errors.Join(cause.Err, err)
		r.end.localCause = cause
	}
	r.mu.Unlock()

	out.Release()
	queued.cancel()
	if loss != nil {
		r.sendReinviteLossBYE(*loss)
	} else if timeout {
		r.finishDialogEnd(true)
	}
}

func (r *sessionRecord) finishDialogEnd(releaseInitial bool) {
	r.releaseEstablishedEnd()
	if releaseInitial && r.role == sipforge.TransactionServer {
		r.releaseServerResources()
		r.releaseProtocol()
	}
	r.flushNotifications()
}

func (r *sessionRecord) claimPeerBYE(dialog *sipforge.Dialog, in *sipforge.ReceiveContext) bool {
	tx := in.Transaction()
	if tx == nil || dialog.Info().State != sipforge.DialogConfirmed {
		return false
	}
	key := tx.Info().Key
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.end.peerReplies == nil {
		r.end.peerReplies = make(map[sipforge.TransactionKey]context.CancelFunc)
	}
	r.end.peerReplies[key] = nil
	return true
}

func (r *sessionRecord) receivePeerBYE(_ *sipforge.Dialog, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	key := tx.Info().Key
	r.mu.Lock()
	cancel, claimed := r.end.peerReplies[key]
	r.mu.Unlock()
	if !claimed {
		return
	}
	if r.retain() {
		defer r.release(false)
	}
	if event.Kind != sipforge.TransactionReceive || event.Previous != sipforge.TransactionNull ||
		event.State != sipforge.TransactionTrying || event.Receive == nil {
		failed := event.Kind == sipforge.TransactionTransportFailure &&
			(event.State == sipforge.TransactionTrying || event.State == sipforge.TransactionProceeding)
		if failed || event.State == sipforge.TransactionCompleted || event.State == sipforge.TransactionTerminated ||
			event.State == sipforge.TransactionDestroyed {
			r.mu.Lock()
			delete(r.end.peerReplies, key)
			r.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			if failed {
				retirePeerBYE(tx)
			}
		}
		r.reportTransaction(tx, event)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), r.service.endpoint.TransactionTimers().TD)
	r.mu.Lock()
	r.end.peerReplies[key] = cancel
	r.mu.Unlock()
	out, err := r.service.endpoint.NewResponse(event.Receive, 200, "")
	if err == nil {
		_, _, err = tx.SendResponse(ctx, out)
	}
	if err != nil {
		out.Release()
		cancel()
		r.mu.Lock()
		delete(r.end.peerReplies, key)
		r.mu.Unlock()
		retirePeerBYE(tx)
	}
	r.mu.Lock()
	if r.end.pendingPeer == nil && r.state != Disconnected {
		r.end.pendingPeer = &Cause{Code: 200, Reason: sip.DefaultReasonPhrase(200), Err: err}
	}
	r.mu.Unlock()
	r.applyPendingPeerBYE()
	r.reportTransaction(tx, event)
}

func retirePeerBYE(tx *sipforge.Transaction) {
	if err := tx.TerminateAfter(time.Nanosecond, 0); errors.Is(err, sipforge.ErrEndpointCapacity) {
		// The transaction event lane owns this callback. Wait for it from a
		// separate owner only if the endpoint cannot schedule the retirement.
		if held := tx.Retain(); held != nil {
			go func() {
				defer held.Release()
				_ = held.Terminate(0)
			}()
		}
	}
}

func (r *sessionRecord) applyPendingPeerBYE() {
	if !r.retain() {
		return
	}
	defer r.release(false)
	r.mu.Lock()
	previous, cause := r.state, r.end.pendingPeer
	if cause == nil || (previous != Confirmed && (r.role != sipforge.TransactionServer || previous != Connecting)) {
		r.mu.Unlock()
		return
	}
	r.end.pendingPeer = nil
	crossing := r.end.automatic || r.end.bye != nil && r.end.bye.admitted
	keepReplay := false
	if !crossing {
		keepReplay = r.role == sipforge.TransactionServer && previous == Connecting && r.server.replay != nil
		r.server.peerEnded = keepReplay
		r.end.participationEnded = true
		r.end.status = 200
		r.setStateLocked(Disconnected, *cause, nil)
	}
	r.mu.Unlock()
	r.endPendingServerReinvite()
	r.endPendingServerUpdate()
	if !crossing {
		r.finishDialogEnd(previous == Connecting && !keepReplay)
	}
}
