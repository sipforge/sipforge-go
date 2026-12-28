package invite

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	reliableServerQueueLimit = 8
	reliableServerQueueBytes = 1 << 20
)

// The session mutex protects reliable progress, including response order and
// the exact outstanding tuple for each INVITE.
type reliableServerState struct {
	usage       *sipforge.DialogUsage
	key         sipforge.DialogKey
	invites     map[uint32]*serverReliableInvite
	prack       *serverReliablePRACK
	responses   map[*sipforge.Transaction]*serverReliablePRACK
	rejections  map[*sipforge.Transaction]context.CancelFunc
	queuedBytes int
}

type serverReliableInvite struct {
	mod         *modification
	cseq        uint32
	first       uint32
	last        uint32
	pending     *serverReliableProgress
	queue       []*serverReliableDraft
	draining    *serverReliableDraft
	stopDrain   func()
	stopTimeout func() bool
	media       bool
	final       bool
	closing     bool
	timeoutCode int
}

type serverReliableDraft struct {
	ctx     context.Context
	done    <-chan struct{}
	out     *sipforge.SendContext
	refusal *Cause
	ending  *reinviteServerEnd
	bytes   int
	retried bool
}

type serverReliableProgress struct {
	attempt       *serverSubmission
	offer         *sdp.SessionDescription
	responseOffer bool
	answersInvite bool
	acknowledged  bool
	early         *serverReliablePendingPRACK
	wire          *sipforge.InviteReplay
	cancel        context.CancelFunc
	ctx           context.Context
	deadline      time.Time
	next          time.Time
	interval      time.Duration
}

func newServerReliableInvite(cseq uint32, mod *modification) *serverReliableInvite {
	return &serverReliableInvite{mod: mod, cseq: cseq, first: 1 + rand.Uint32N(math.MaxInt32)}
}

func (inv *serverReliableInvite) permitsEmptySuccess() bool {
	return inv != nil && (inv.media || inv.pending != nil && inv.pending.attempt.description != nil)
}

func (inv *serverReliableInvite) permitsProvisionalDefault() bool {
	return inv == nil || !inv.media && (inv.pending == nil || inv.pending.attempt.description == nil)
}

func (inv *serverReliableInvite) timeoutFinal(code int) bool {
	return inv != nil && inv.closing && inv.timeoutCode == code
}

func (r *sessionRecord) reserveReliablePRACKUsageLocked() error {
	server := &r.reliableServer
	key := r.dialog.Info().Key
	if server.usage != nil && server.key == key {
		return nil
	}
	method, _ := sip.BorrowMethod([]byte("PRACK"))
	usage, err := r.dialog.AddUsage(sipforge.DialogUsageOptions{
		MethodToken:   method,
		Receive:       r.claimReliablePRACK,
		OnTransaction: r.receiveReliablePRACK,
	})
	if err != nil {
		return err
	}
	server.usage.Release()
	server.usage, server.key = usage, key
	return nil
}

func (r *sessionRecord) queueReliableServerLocked(inv *serverReliableInvite, ctx context.Context, done <-chan struct{}, out *sipforge.SendContext, attempt *serverSubmission, ending *reinviteServerEnd, draining *serverReliableDraft) (bool, error) {
	if inv == nil {
		return false, nil
	}
	if inv.closing && attempt.code != inv.timeoutCode {
		return false, sipforge.ErrTransactionState
	}
	if draining != nil {
		return false, nil
	}
	code := attempt.code
	pendingSDP := inv.pending != nil && inv.pending.attempt.description != nil
	prack := r.reliableServer.prack
	waitingForMedia := pendingSDP || prack != nil && prack.invite == inv
	deferred := code > 100 && code < 200 && (inv.pending != nil || prack != nil && prack.invite == inv || inv.draining != nil || len(inv.queue) != 0) ||
		code >= 200 && code < 300 && (waitingForMedia || inv.draining != nil)
	if !deferred {
		return false, nil
	}
	count := len(inv.queue)
	if inv.draining != nil {
		count++
	}
	if inv.final || count >= reliableServerQueueLimit {
		return false, sipforge.ErrEndpointCapacity
	}
	if reliableDraftCanceled(done) {
		return false, context.Canceled
	}
	for _, queued := range inv.queue {
		if queued.out.Message().StatusCode() >= 200 {
			return false, sipforge.ErrTransactionState
		}
	}
	size, err := out.Message().RequiredCapacity()
	if err != nil {
		return false, err
	}
	if size > reliableServerQueueBytes-r.reliableServer.queuedBytes {
		return false, sipforge.ErrEndpointCapacity
	}
	inv.queue = append(inv.queue, &serverReliableDraft{ctx: ctx, done: done, out: out.Retain(), refusal: attempt.refusal, ending: ending, bytes: size})
	r.reliableServer.queuedBytes += size
	out.Release()
	return true, nil
}

func reliableDraftCanceled(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}
func (r *sessionRecord) stageReliableServerLocked(inv *serverReliableInvite, out *sipforge.SendContext, attempt *serverSubmission, remoteOffer *sdp.SessionDescription) (*serverReliableProgress, error) {
	if inv == nil || attempt.code <= 100 || attempt.code >= 200 {
		return nil, clearReliableProvisional(out.Message())
	}
	if inv.pending != nil || inv.final || inv.closing || inv.last == math.MaxUint32 {
		return nil, sipforge.ErrTransactionState
	}
	if current := r.reliableServer.invites[inv.cseq]; current != nil && current != inv {
		return nil, sipforge.ErrTransactionState
	}
	if err := r.reserveReliablePRACKUsageLocked(); err != nil {
		return nil, err
	}
	seq := inv.first
	if inv.last != 0 {
		seq = inv.last + 1
	}
	if err := putReliableProvisional(out.Message(), seq); err != nil {
		return nil, err
	}
	if r.reliableServer.invites[inv.cseq] != inv {
		if !r.retain() {
			return nil, sipforge.ErrDialogState
		}
		if r.reliableServer.invites == nil {
			r.reliableServer.invites = make(map[uint32]*serverReliableInvite)
		}
		r.reliableServer.invites[inv.cseq] = inv
	}
	attempt.rseq = seq
	progress := &serverReliableProgress{attempt: attempt, offer: remoteOffer,
		responseOffer: remoteOffer == nil && !inv.media && attempt.description != nil,
		answersInvite: remoteOffer != nil && !inv.media && attempt.description != nil}
	inv.pending = progress
	return progress, nil
}

func validateReliableServerDescription(inv *serverReliableInvite, code int, description, remoteOffer, preview *sdp.SessionDescription) error {
	if inv == nil {
		return validateServerDescription(code, description, remoteOffer, preview)
	}
	switch {
	case code > 100 && code < 200 && remoteOffer == nil && !inv.media:
		if description == nil && inv.pending != nil && inv.pending.responseOffer {
			return nil
		}
		if description == nil {
			return fmt.Errorf("%w: first reliable response to offerless INVITE requires an offer", ErrInvalidDescription)
		}
		return nil
	case code > 100 && code < 200 && inv.media:
		if description != nil && (inv.mod != nil || preview == nil || !clientDescriptionsEqual(preview, description)) {
			return fmt.Errorf("%w: reliable progress cannot start another offer", ErrInvalidDescription)
		}
		return nil
	case code >= 200 && code < 300 && inv.permitsEmptySuccess():
		// Redundant SDP in a successful INVITE response cannot overwrite
		// descriptions that were committed by a reliable exchange.
		return nil
	default:
		return validateServerDescription(code, description, remoteOffer, preview)
	}
}

func (r *sessionRecord) nativeReliableServerResponse(ctx context.Context, tx *sipforge.Transaction, out *sipforge.SendContext, inv *serverReliableInvite, progress *serverReliableProgress) (sipforge.TransportSendResult, bool, error) {
	return tx.SendInviteProvisionalWithReplay(ctx, out, func(wire *sipforge.InviteReplay, admitted time.Time, timers sipforge.TransactionTimers) {
		r.captureReliableServerProgress(inv, progress, wire, admitted, timers)
	})
}

func (r *sessionRecord) captureReliableServerProgress(inv *serverReliableInvite, progress *serverReliableProgress, wire *sipforge.InviteReplay, admitted time.Time, timers sipforge.TransactionTimers) {
	r.mu.Lock()
	if r.reliableServer.invites[inv.cseq] != inv {
		r.mu.Unlock()
		wire.Release()
		return
	}
	inv.last = progress.attempt.rseq
	if inv.pending != progress || progress.acknowledged {
		r.mu.Unlock()
		wire.Release()
		return
	}
	progress.deadline = admitted.Add(64 * timers.T1)
	progress.next = admitted.Add(timers.T1)
	progress.interval = timers.T1
	progress.ctx, progress.cancel = context.WithDeadline(context.Background(), progress.deadline)
	progress.wire = wire
	early := progress.early
	progress.early = nil
	if inv.final {
		progress.cancel()
	}
	r.mu.Unlock()
	r.scheduleReliableServerProgress(inv, progress)
	if early != nil {
		r.handleReliablePRACK(early.tx, early.in, early.borrow)
		early.release()
	}
}

func (r *sessionRecord) scheduleReliableServerProgress(inv *serverReliableInvite, progress *serverReliableProgress) {
	r.mu.Lock()
	if inv.pending != progress || progress.wire == nil {
		r.mu.Unlock()
		return
	}
	at := progress.deadline
	if !inv.final && progress.next.Before(at) {
		at = progress.next
	}
	wire := progress.wire
	r.mu.Unlock()
	if err := wire.After(max(0, time.Until(at)), func() {
		r.reliableServerProgressDue(inv, progress)
	}); err != nil {
		r.expireReliableServerProgress(inv, progress)
	}
}

func (r *sessionRecord) reliableServerProgressDue(inv *serverReliableInvite, progress *serverReliableProgress) {
	r.mu.Lock()
	if inv.pending != progress || progress.wire == nil {
		r.mu.Unlock()
		return
	}
	now := time.Now()
	if !now.Before(progress.deadline) {
		r.mu.Unlock()
		r.expireReliableServerProgress(inv, progress)
		return
	}
	repeat := !inv.final && !now.Before(progress.next)
	wire, ctx := progress.wire, progress.ctx
	if repeat {
		progress.interval *= 2
		progress.next = progress.next.Add(progress.interval)
		if !progress.next.After(now) {
			progress.next = now.Add(progress.interval)
		}
	}
	r.mu.Unlock()
	if repeat {
		_ = wire.Repeat(ctx)
	}
	r.scheduleReliableServerProgress(inv, progress)
}

func (r *sessionRecord) expireReliableServerProgress(inv *serverReliableInvite, progress *serverReliableProgress) {
	r.mu.Lock()
	if inv.pending != progress {
		r.mu.Unlock()
		return
	}
	inv.pending, inv.closing = nil, true
	inv.timeoutCode = 504
	if inv.mod != nil && inv.mod.server.executed && inv.media && progress.attempt.description == nil {
		inv.timeoutCode = 200
	}
	queue := r.takeReliableServerQueueLocked(inv)
	pending := !inv.final
	r.mu.Unlock()
	progress.release()
	releaseReliableServerQueue(queue)
	if pending {
		r.sendReliableServerTimeout(inv)
	}
	r.finishReliableServerInvite(inv)
}

func (r *sessionRecord) sendReliableServerTimeout(inv *serverReliableInvite) {
	r.mu.Lock()
	if inv.final {
		r.mu.Unlock()
		return
	}
	timer := time.AfterFunc(r.service.endpoint.TransactionTimers().TD, func() {
		r.retireReliableServerTimeout(inv, 0)
	})
	inv.stopTimeout = timer.Stop
	code := inv.timeoutCode
	r.mu.Unlock()
	var out *sipforge.SendContext
	var err error
	if inv.mod == nil {
		out, err = (&Session{record: r}).PrepareResponse(code, "", nil)
		if err == nil {
			_, _, err = r.sendInitialServerResponse(context.Background(), out, nil)
		}
	} else {
		out, err = r.prepareReinviteResponse(inv.mod, code, "", nil, nil)
		if err == nil {
			err = r.sendReinviteResponse(context.Background(), inv.mod, out, nil)
		}
	}
	if err != nil {
		out.Release()
		r.retireReliableServerTimeout(inv, code)
	}
}

func (r *sessionRecord) reliableServerTxLocked(inv *serverReliableInvite) *sipforge.Transaction {
	if inv.mod != nil {
		return inv.mod.tx
	}
	return r.server.tx
}

func (r *sessionRecord) retireReliableServerTimeout(inv *serverReliableInvite, attempted int) {
	if inv == nil {
		return
	}
	r.mu.Lock()
	var tx *sipforge.Transaction
	if !inv.final && inv.closing && (attempted == 0 || attempted == inv.timeoutCode) {
		tx = r.reliableServerTxLocked(inv).Retain()
	}
	r.mu.Unlock()
	if tx != nil {
		defer tx.Release()
		_ = tx.RetirePendingInvite()
	}
}

func (r *sessionRecord) reliableServerResponseFailed(inv *serverReliableInvite, attempt *serverSubmission) {
	if inv == nil || attempt == nil {
		return
	}
	r.mu.Lock()
	progress := inv.pending
	if progress == nil || progress.attempt != attempt {
		r.mu.Unlock()
		return
	}
	inv.pending = nil
	r.mu.Unlock()
	r.rejectEarlyReliablePRACK(progress)
	progress.release()
	r.drainReliableServer(inv)
	r.finishReliableServerInvite(inv)
}

func (r *sessionRecord) finalizeReliableServerInvite(inv *serverReliableInvite) {
	if inv == nil {
		return
	}
	r.mu.Lock()
	inv.final = true
	if inv.stopTimeout != nil {
		inv.stopTimeout()
		inv.stopTimeout = nil
	}
	queue := r.takeReliableServerQueueLocked(inv)
	var unadmitted *serverReliableProgress
	if inv.pending != nil && inv.pending.wire == nil {
		unadmitted, inv.pending = inv.pending, nil
	}
	if inv.pending != nil && inv.pending.cancel != nil {
		inv.pending.cancel()
	}
	r.mu.Unlock()
	r.rejectEarlyReliablePRACK(unadmitted)
	unadmitted.release()
	releaseReliableServerQueue(queue)
	r.finishReliableServerInvite(inv)
}

func (r *sessionRecord) finishReliableServerInvite(inv *serverReliableInvite) {
	r.mu.Lock()
	prack := r.reliableServer.prack
	release := inv.pending == nil && inv.draining == nil && len(inv.queue) == 0 && inv.stopTimeout == nil &&
		(prack == nil || prack.invite != inv) &&
		r.reliableServer.invites[inv.cseq] == inv
	if release {
		delete(r.reliableServer.invites, inv.cseq)
	}
	r.mu.Unlock()
	if release {
		r.release(false)
	}
}

func (r *sessionRecord) drainReliableServer(inv *serverReliableInvite) {
	if inv == nil {
		return
	}
	r.mu.Lock()
	var submission *serverSubmission
	if inv.mod == nil {
		submission = r.server.submission
	} else {
		submission = inv.mod.server.submission
	}
	prack := r.reliableServer.prack
	if inv.final || inv.closing || prack != nil && prack.invite == inv || inv.stopDrain != nil ||
		submission != nil || inv.draining != nil || len(inv.queue) == 0 {
		r.mu.Unlock()
		return
	}
	index := 0
	if inv.pending != nil {
		if inv.pending.attempt.description != nil {
			r.mu.Unlock()
			return
		}
		index = slices.IndexFunc(inv.queue, func(draft *serverReliableDraft) bool {
			code := draft.out.Message().StatusCode()
			return code >= 200 && code < 300
		})
		if index < 0 {
			r.mu.Unlock()
			return
		}
	}
	draft := inv.queue[index]
	inv.queue = slices.Delete(inv.queue, index, index+1)
	inv.draining = draft
	r.mu.Unlock()

	var err error
	if inv.mod == nil {
		_, _, err = r.sendInitialReliableQueuedResponse(draft.ctx, draft.out, draft.refusal, draft)
	} else {
		err = r.sendReinviteReliableQueuedResponse(draft.ctx, inv.mod, draft.out, draft.ending, draft)
	}
	r.mu.Lock()
	if inv.draining == draft {
		inv.draining = nil
		if err != nil && r.retryReliableDraftLocked(inv, draft, err) {
			r.mu.Unlock()
			return
		}
		r.reliableServer.queuedBytes -= draft.bytes
		if err != nil && !inv.final && !inv.closing {
			r.notifyExchangeLocked(ExchangeResult{Err: err})
		}
	}
	more := len(inv.queue) != 0
	r.mu.Unlock()
	if err != nil {
		draft.out.Release()
		r.flushNotifications()
	}
	if more {
		r.drainReliableServer(inv)
	}
	r.finishReliableServerInvite(inv)
}

func (r *sessionRecord) retryReliableDraftLocked(inv *serverReliableInvite, draft *serverReliableDraft, err error) bool {
	if draft.retried || inv.final || inv.closing || reliableDraftCanceled(draft.done) ||
		(!errors.Is(err, sipforge.ErrTransactionState) && !errors.Is(err, sipforge.ErrEndpointCapacity)) {
		return false
	}
	// A temporary lane or transport reservation can complete after the
	// independent PRACK starts draining this INVITE's queue.
	stop, timerErr := r.dialog.After(r.service.endpoint.TransactionTimers().T1, func() {
		r.mu.Lock()
		inv.stopDrain = nil
		r.mu.Unlock()
		r.drainReliableServer(inv)
	})
	if timerErr != nil {
		return false
	}
	draft.retried = true
	inv.stopDrain = stop
	inv.queue = slices.Insert(inv.queue, 0, draft)
	return true
}

func (r *sessionRecord) takeReliableServerQueueLocked(inv *serverReliableInvite) []*serverReliableDraft {
	queue := inv.queue
	inv.queue = nil
	if inv.stopDrain != nil {
		inv.stopDrain()
		inv.stopDrain = nil
	}
	for _, draft := range queue {
		r.reliableServer.queuedBytes -= draft.bytes
	}
	return queue
}

func (progress *serverReliableProgress) release() {
	if progress != nil {
		if progress.cancel != nil {
			progress.cancel()
		}
		progress.wire.Release()
		progress.early.release()
	}
}

func releaseReliableServerQueue(queue []*serverReliableDraft) {
	for _, draft := range queue {
		draft.out.Release()
	}
}
