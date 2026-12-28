package endpoint

import (
	"cmp"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func cancelChallengeStatus(status int) bool {
	return status == 401 || status == 407
}

// FindCancelTarget acquires the live INVITE server transaction matching the
// received CANCEL's top Via branch, sent-by and CSeq number. Release the
// returned handle after use. An invalid or unmatched CANCEL returns nil.
func (e *Endpoint) FindCancelTarget(in *ReceiveContext) *Transaction {
	key, cseq, err := e.cancelTargetIdentity(in)
	if err != nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if target := e.findCancelTargetLocked(key, cseq); target != nil {
		return target.retain("caller")
	}
	return nil
}

func (e *Endpoint) cancelTargetIdentity(in *ReceiveContext) (TransactionKey, uint32, error) {
	if e == nil || in == nil || in.endpoint != e || !in.message.IsRequest() || in.message.Method().Kind() != sip.MethodCancel {
		return TransactionKey{}, 0, ErrInvalidTransaction
	}
	cseq, _, err := transaction.CSeq(in.message, false)
	if err != nil {
		return TransactionKey{}, 0, err
	}
	invite, _ := sip.BorrowMethod([]byte("INVITE"))
	key, err := in.TransactionKey(TransactionServer, invite)
	return key, cseq, err
}

func (e *Endpoint) findCancelTargetLocked(key TransactionKey, cseq uint32) *transactionRecord {
	target := e.transactions.Find(key)
	if e.closing || target == nil || !target.IsInviteServer() || target.Identity.CSeq != cseq {
		return nil
	}
	if _, _, expired := target.inviteServerExpiryLocked(time.Now()); expired {
		return nil
	}
	return target
}

func (e *Endpoint) findSubscriptionCancelTargetLocked(key TransactionKey, cseq uint32) *transactionRecord {
	if e.closing {
		return nil
	}
	now := time.Now()
	for _, method := range [...]string{"SUBSCRIBE", "NOTIFY"} {
		key = key.WithMethod(method)
		target := e.transactions.Find(key)
		if target != nil && target.Identity.CSeq == cseq &&
			!target.server.CompletionExpired(now) {
			return target
		}
	}
	return nil
}

func (e *Endpoint) receiveSubscriptionCancel(in *ReceiveContext, key TransactionKey) bool {
	cseq, _, err := transaction.CSeq(in.message, false)
	if err != nil {
		return false
	}
	e.mu.Lock()
	found := e.findSubscriptionCancelTargetLocked(key, cseq) != nil
	e.mu.Unlock()
	if !found {
		return false
	}
	_, _, err = e.respondToCancel(e.statelessContext, in, StatefulResponseOptions{})
	if errors.Is(err, ErrTransactionExists) {
		e.receiveRegisteredTransaction(in, key, false, 0)
	}
	return true
}

// RespondToCancel answers a received CANCEL through an independent non-INVITE
// server transaction. A matching INVITE yields 200 and a pending target sends
// its own 487 unless its change is marked executed. A matching SUBSCRIBE or
// NOTIFY yields 200 and continues independently. A missing target yields 481.
// Keep in live for the call. The context applies to the CANCEL response.
// Once admitted, the INVITE's own lane and endpoint lifetime govern its final
// response.
// For an untagged CANCEL, its response uses the target's To tag when available.
func (e *Endpoint) RespondToCancel(ctx context.Context, in *ReceiveContext, options StatefulResponseOptions) (TransportSendResult, bool, error) {
	const op = "respond to SIP CANCEL"
	result, pending, err := e.respondToCancel(ctx, in, options)
	return result, pending, endpointError(op, "", err)
}

func (e *Endpoint) respondToCancel(ctx context.Context, in *ReceiveContext, options StatefulResponseOptions) (TransportSendResult, bool, error) {
	var zero TransportSendResult
	if e == nil || e.done == nil {
		return zero, false, ErrEndpointClosed
	}
	key, cseq, err := e.cancelTargetIdentity(in)
	if err != nil {
		return zero, false, err
	}
	if ctx == nil {
		return zero, false, ErrInvalidTransaction
	}
	if in.transaction != nil {
		return zero, false, ErrTransactionState
	}
	caller, err := e.captureDiagnosticTransactionSendContext(ctx)
	if err != nil {
		return zero, false, err
	}
	identity, err := transaction.ServerIdentity(in.message, false)
	if err != nil {
		return zero, false, err
	}
	fields, err := collectResponseFields(in.message, false)
	if err != nil {
		return zero, false, err
	}
	to := fields.rows[fields.toIndex]
	fields.method, _ = sip.BorrowMethod([]byte("INVITE"))
	fallback := e.responseTag(fields)

	e.mu.Lock()
	tx, err := e.registerTransactionLocked(identity, nil, nil)
	if err != nil {
		e.mu.Unlock()
		return zero, false, err
	}
	r := tx.record
	r.server.compositeReserved = true
	event, hold := r.claimReceiveLocked(in)
	target := e.findCancelTargetLocked(key, cseq)
	status := 481
	var tag string
	var reserved bool
	var reservationErr error
	var subscriptionReplay *transactionReplay
	if target != nil {
		status = 200
		cancel := &target.inviteServer.cancel
		tags := cancel.tags
		tag = cmp.Or(target.dialogCancelTagLocked(), tags.Response, tags.Staged, tags.Prepared, tags.Waiting, cancel.defaultTag)
		if tag == "" && !fields.toHasTag {
			tag = string(fallback[:])
		}
		if target.pendingInviteCancellationLocked() && cancel.CanReserve() {
			if target.pinInviteCancelTagLocked(tag) {
				cancel.Reserve()
				reserved = true
			} else {
				reservationErr = ErrEndpointCapacity
			}
		}
	} else if subscription := e.findSubscriptionCancelTargetLocked(key, cseq); subscription != nil {
		status = 200
		if !fields.toHasTag {
			fields.method = subscription.Identity.Method
			if subscription.server.finalCommitted {
				subscriptionReplay = subscription.server.replay
				if subscriptionReplay != nil {
					subscriptionReplay.refs.Add(1)
				}
			}
		}
	}
	e.mu.Unlock()
	if target == nil && status == 200 && !fields.toHasTag {
		if subscriptionReplay != nil {
			original, parseErr := sip.Parse(subscriptionReplay.wire)
			if parseErr == nil {
				tag = responseToTag(original)
			}
			subscriptionReplay.releaseUse()
		}
		if tag == "" {
			subscriptionTag := e.responseTag(fields)
			tag = string(subscriptionTag[:])
		}
	}
	defer tx.Release()
	var out *SendContext
	err = reservationErr
	if err == nil {
		out, err = e.NewResponse(in, status, "")
	}
	if err == nil && tag != "" {
		err = applyCancelResponseTag(out.Message(), to, tag)
	}
	if err != nil {
		out.Release()
		defer r.releaseEventLane(hold)
		if reserved {
			target.settleCancelAdmission(false, nil)
		}
		r.retireInLane(TransactionLocalTermination, 0, nil)
		return zero, false, err
	}
	defer func() {
		if out.live() {
			out.Release()
		}
	}()
	guard := serverResponseGuard{expectedTag: responseToTag(out.Message())}
	if reserved {
		guard.admitLocked = func() error { return target.claimCancelWireLocked(tag) }
	}
	var settled sync.Once
	var admitted atomic.Bool
	guard.onAdmission = func(accepted bool) {
		settled.Do(func() {
			admitted.Store(accepted)
			if !accepted {
				// No final crossed admission. Let a later request reach the
				// transaction user rather than retaining an orphaned exchange.
				r.queueProtocolAction(func() { r.retireInLane(TransactionLocalTermination, 0, nil) }, nil)
			}
			if reserved {
				target.settleCancelAdmission(accepted, r)
			}
		})
	}
	result, pending, err := r.sendCompositeFinal(caller, out, event, hold, options, guard)
	if err == nil && !pending && !admitted.Load() && result.Err != nil {
		return zero, false, result.Err
	}
	if err == nil && options.WithTransaction != nil {
		options.WithTransaction(r.borrowed)
	}
	return result, pending, err
}

// The original response fields and currently usable tag are counted while
// retained. Only the INVITE lane may consume the pending response template.
type inviteServerCancellation struct {
	template    *SendContext
	originalTo  sip.Header
	defaultTag  string
	tags        transaction.InviteCancelTags
	charge      int
	tagCharge   int
	templateErr error
	transaction.InviteCancellation
}

// MarkInviteExecuted claims that the pending in-dialog server INVITE's change
// has taken effect. A matching CANCEL will still receive 200 but the INVITE
// transaction will leave its final response to the owner. If cancellation
// already reserved the pending INVITE, the claim fails with ErrTransactionState.
func (tx *Transaction) MarkInviteExecuted() error {
	const op = "mark SIP re-INVITE executed"
	if tx == nil || tx.record == nil || !tx.record.IsInviteServer() {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	r := tx.record
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return endpointError(op, "", ErrEndpointClosed)
	}
	if !r.registration.Valid() || r.dialog == nil || r.dialog.initialTx == r ||
		r.dialog.Info.State != DialogConfirmed || !r.pendingInviteCancellationLocked() ||
		r.inviteServer.cancel.Reserved() || r.inviteServer.activeStatus >= 300 ||
		(r.inviteServer.waiting != nil && r.inviteServer.waiting.out.Message().StatusCode() >= 300) {
		return endpointError(op, "", ErrTransactionState)
	}
	r.inviteServer.cancel.MarkExecuted()
	return nil
}

func (r *transactionRecord) pendingInviteCancellationLocked() bool {
	return r.Phase.Unanswered()
}

func (r *transactionRecord) dialogCancelTagLocked() string {
	if r.dialog == nil {
		return ""
	}
	return r.dialog.Info.Key.LocalTag
}

func (r *transactionRecord) captureInviteCancellationTemplate(in *ReceiveContext) {
	e := r.endpoint
	out, err := e.NewResponse(in, 487, "")
	var to sip.Header
	var fallback string
	var size int
	if err == nil {
		to, err = transaction.Singleton(in.message, "To", "t", sip.HeaderTo)
	}
	if err == nil {
		fallback = responseToTag(out.Message())
		size, err = out.Message().RequiredCapacity()
	}
	e.mu.Lock()
	cancel := &r.inviteServer.cancel
	if err == nil {
		room := e.limits.TransactionBytes - e.transactions.Bytes()
		if size > room || len(to.Value())+len(to.WireName())+len(fallback) > room-size {
			err = ErrEndpointCapacity
		} else {
			cancel.charge = size + len(to.Value()) + len(to.WireName()) + len(fallback)
			e.transactions.Charge(cancel.charge)
			cancel.template, cancel.originalTo, cancel.defaultTag = out, to.Clone(), fallback
			r.updateInviteCancelTagsLocked(cancel.tags)
			out = nil
		}
	}
	cancel.templateErr = err
	e.mu.Unlock()
	out.Release()
}

func responseToTag(message *sip.Message) string {
	to, err := transaction.Singleton(message, "To", "t", sip.HeaderTo)
	if err != nil {
		return ""
	}
	address, _ := to.Address()
	tag, _ := address.Tag()
	return string(tag)
}

func applyCancelResponseTag(message *sip.Message, original sip.Header, tag string) error {
	index, _, present := message.FindHeaderByName([]byte("To"), []byte("t"), 0)
	if !present {
		return ErrInvalidTransaction
	}
	// An existing request tag remains authoritative for its response even
	// if a peer sent different To tags under the same transaction key.
	to, err := appendAddressTag(original, []byte(tag))
	if err != nil {
		return err
	}
	return message.ReplaceHeader(index, to)
}

func (r *transactionRecord) settleCancelAdmission(admitted bool, outer *transactionRecord) {
	e := r.endpoint
	e.mu.Lock()
	cancel := &r.inviteServer.cancel
	if !admitted || e.closing || !r.registration.Valid() || !r.pendingInviteCancellationLocked() {
		cancel.ReleaseReservation()
		r.pinInviteCancelTagLocked("")
		e.mu.Unlock()
		return
	}
	cancel.Accept()
	e.mu.Unlock()
	r.queueProtocolActionTo(outer, r.runInviteCancellation, nil)
}

// claimCancelWireLocked runs at the same transport admission boundary as the
// INVITE check. An earlier response can change its tag before the CANCEL has
// been admitted. In that case the stale CANCEL response is refused.
func (r *transactionRecord) claimCancelWireLocked(tag string) error {
	cancel := &r.inviteServer.cancel
	tags := cancel.tags
	current := cmp.Or(r.dialogCancelTagLocked(), tags.Staged, tags.Response, tags.Prepared, tags.Waiting)
	return cancel.ClaimWire(tag, current)
}

func (r *transactionRecord) scheduleInviteCancellationLocked() {
	cancel := &r.inviteServer.cancel
	available := !r.endpoint.closing && r.server.ready && !r.server.active && r.inviteServer.waiting == nil
	if !cancel.Schedule(available) {
		return
	}
	r.Lane.Enqueue(transaction.Action{Run: r.runInviteCancellation})
}

func (r *transactionRecord) runInviteCancellation() {
	e := r.endpoint
	e.mu.Lock()
	cancel := &r.inviteServer.cancel
	available := !e.closing && r.registration.Valid() && r.pendingInviteCancellationLocked() &&
		r.server.ready && !r.server.active && r.inviteServer.waiting == nil
	if !cancel.ClaimSchedule(available) {
		e.mu.Unlock()
		return
	}
	tag := cmp.Or(r.dialogCancelTagLocked(), cancel.tags.Selected, cancel.defaultTag)
	out, to, err := cancel.template, cancel.originalTo, cancel.templateErr
	if err == nil {
		err = r.server.routeErr
	}
	if out == nil && err == nil {
		err = ErrTransactionState
	}
	if err != nil {
		cancel.Reset()
		r.pinInviteCancelTagLocked("")
		state, status := r.Phase.State, r.Phase.Status
		e.mu.Unlock()
		r.notifyInviteServer(TransactionEvent{
			Kind: TransactionTransportFailure, Previous: state, State: state,
			StatusCode: status, AttemptedStatusCode: 487, Err: err,
		})
		return
	}
	cancel.BeginSend()
	ctx, stop := context.WithCancel(e.statelessContext)
	response := serverResponse{ctx: ctx, cancel: stop, done: ctx.Done()}
	r.claimInviteResponseLocked(response, 487)
	e.mu.Unlock()
	// This lane keeps the template alive independently of CANCEL's response.
	message, err := out.Message().Clone()
	if err == nil && tag != "" {
		err = applyCancelResponseTag(message, to, tag)
	}
	if err != nil {
		defer response.stop()
		r.completeInviteServerResponse(487, time.Now(), TransportSendResult{Err: err}, nil, false)
		return
	}
	response.out = newSendContext(e, message)
	response.out.shared.webSocketResponse = out.shared.webSocketResponse
	response.expectedTag = responseToTag(message)
	// An accepted attempt reports failures through transaction completion.
	_, _, _ = r.startServerResponse(response, true)
}

func (r *transactionRecord) stageInviteResponseTag(status int, tag string) error {
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := r.checkInviteResponseTagLocked(status, tag); err != nil {
		return err
	}
	if status == 100 && r.dialog != nil {
		tag = ""
	}
	tags := r.inviteServer.cancel.tags
	tags.Staged, tags.Prepared = tag, ""
	if !r.updateInviteCancelTagsLocked(tags) {
		return ErrEndpointCapacity
	}
	return nil
}

func (r *transactionRecord) checkInviteResponseTagLocked(status int, tag string) error {
	if status == 100 && r.dialog != nil {
		return nil
	}
	cancel := &r.inviteServer.cancel
	return cancel.ValidateResponseTag(tag, cancel.tags.Selected)
}

func (r *transactionRecord) prepareInviteResponseTagLocked(status int, tag string, waiting bool) error {
	if status == 100 && r.dialog != nil {
		tag = ""
	}
	tags := r.inviteServer.cancel.tags
	if waiting {
		tags.Waiting = tag
	} else {
		tags.Prepared = tag
	}
	if !r.updateInviteCancelTagsLocked(tags) {
		return ErrEndpointCapacity
	}
	return nil
}

func (r *transactionRecord) takeWaitingInviteResponseTagLocked(activate bool) {
	tags := r.inviteServer.cancel.tags
	if activate {
		tags.Prepared = tags.Waiting
	}
	tags.Waiting = ""
	r.updateInviteCancelTagsLocked(tags)
}

func (r *transactionRecord) commitInviteResponseTagLocked() {
	tags := r.inviteServer.cancel.tags
	if tags.Staged != "" {
		tags.Response = tags.Staged
	}
	tags.Staged, tags.Prepared = "", ""
	r.updateInviteCancelTagsLocked(tags)
}

func (r *transactionRecord) rollbackInviteResponseTagLocked() {
	tags := r.inviteServer.cancel.tags
	tags.Staged, tags.Prepared = "", ""
	r.updateInviteCancelTagsLocked(tags)
}

func (r *transactionRecord) pinInviteCancelTagLocked(tag string) bool {
	tags := r.inviteServer.cancel.tags
	tags.Selected = tag
	return r.updateInviteCancelTagsLocked(tags)
}

func (r *transactionRecord) updateInviteCancelTagsLocked(tags transaction.InviteCancelTags) bool {
	e := r.endpoint
	cancel := &r.inviteServer.cancel
	tags, charge := tags.Intern(cancel.defaultTag)
	delta := charge - cancel.tagCharge
	if delta > 0 && delta > e.limits.TransactionBytes-e.transactions.Bytes() {
		return false
	}
	e.transactions.Charge(delta)
	cancel.tags, cancel.tagCharge = tags, charge
	return true
}

func (r *transactionRecord) dropInviteCancellationTemplateLocked() *SendContext {
	cancel := &r.inviteServer.cancel
	out := cancel.template
	r.releaseDialogServerRefreshLocked()
	r.endpoint.transactions.Charge(-cancel.charge)
	cancel.template, cancel.originalTo, cancel.defaultTag, cancel.charge = nil, sip.Header{}, "", 0
	cancel.Reset()
	r.pinInviteCancelTagLocked("")
	return out
}
