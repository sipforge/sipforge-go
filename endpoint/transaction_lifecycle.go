package endpoint

import (
	"time"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// FeedRequest delivers a matching request to this server transaction. Its
// first request enters Trying. The owner callback finishes before this call
// returns. Keep in live for the call and feed outside this transaction's
// owner callbacks. An owner that associates a successful ACK may feed it
// to an Accepted INVITE with the same Call-ID and numeric CSeq.
func (tx *Transaction) FeedRequest(in *ReceiveContext) error {
	const action = "feed SIP transaction request"
	if tx == nil || tx.record == nil || in == nil || in.message == nil || !in.message.IsRequest() || in.endpoint != tx.record.endpoint {
		return endpointError(action, "", ErrInvalidTransaction)
	}
	if in.transaction != nil {
		return endpointError(action, "", ErrTransactionState)
	}
	record := tx.record
	if record.IsInviteServer() && in.message.Method().Kind() == sip.MethodAck {
		return endpointError(action, "", record.feedInviteServerACK(in))
	}
	key, err := transaction.WireKey(in.message)
	if err != nil {
		return endpointError(action, "", err)
	}
	if record.Identity.Key != key {
		return endpointError(action, "", ErrInvalidTransaction)
	}
	e := record.endpoint
	e.mu.Lock()
	if err := record.waitEventLaneLocked(); err != nil {
		e.mu.Unlock()
		return endpointError(action, "", err)
	}
	if !record.matchesServerDialogRequestLocked(in.message) {
		e.mu.Unlock()
		return endpointError(action, "", ErrInvalidDialog)
	}
	event, hold := record.claimReceiveLocked(in)
	e.mu.Unlock()
	record.deliverReceive(event, hold)
	return nil
}

func (r *transactionRecord) feedInviteServerACK(in *ReceiveContext) error {
	key, sequence, err := transaction.InviteServerACKKey(in.message)
	if err != nil {
		return err
	}
	var callID string
	if key != r.Identity.Key {
		header, err := transaction.Singleton(in.message, "Call-ID", "i", sip.HeaderCallID)
		if err != nil {
			return err
		}
		value, _ := header.CallID()
		callID = string(value)
	}
	e := r.endpoint
	e.mu.Lock()
	if err := r.waitEventLaneLocked(); err != nil {
		e.mu.Unlock()
		return err
	}
	if !r.AcceptsInviteACK() || !r.matchesServerACKDialogLocked(in.message, sequence) ||
		(key != r.Identity.Key && (r.Phase.State != TransactionAccepted || sequence != r.Identity.CSeq || callID != r.server.callID)) {
		e.mu.Unlock()
		return ErrInvalidTransaction
	}
	event, hold := r.claimReceiveLocked(in)
	e.mu.Unlock()
	r.deliverReceive(event, hold)
	return nil
}

// receiveTransaction is the optional transaction module's receive hook.
func (e *Endpoint) receiveTransaction(in *ReceiveContext) bool {
	request := in.message.IsRequest()
	if in.transaction != nil {
		return true
	}
	ack := request && in.message.Method().Kind() == sip.MethodAck
	var key TransactionKey
	var sequence uint32
	var err error
	if ack {
		key, sequence, err = transaction.InviteServerACKKey(in.message)
	} else {
		key, err = transaction.WireKey(in.message)
	}
	if err != nil {
		return !request
	}
	if e.receiveRegisteredTransaction(in, key, ack, sequence) {
		return true
	}
	if request {
		if in.message.Method().Kind() == sip.MethodCancel && e.receiveSubscriptionCancel(in, key) {
			return true
		}
		return e.receiveDialogRequest(in, key, ack, sequence)
	}
	// Unmatched responses are consumed at this stage (RFC 6026 Sections
	// 8.9 and 8.10).
	return true
}

func (e *Endpoint) receiveRegisteredTransaction(in *ReceiveContext, key TransactionKey, ack bool, sequence uint32) bool {
	e.mu.Lock()
	record := e.transactions.Find(key)
	if record == nil || record.waitEventLaneLocked() != nil ||
		(ack && (!record.AcceptsInviteACK() || !record.matchesServerACKDialogLocked(in.message, sequence))) ||
		(in.message.IsRequest() && !record.matchesServerDialogRequestLocked(in.message)) {
		e.mu.Unlock()
		return false
	}
	if ack && record.dialog != nil && record.Phase.State == TransactionAccepted {
		e.mu.Unlock()
		return false // Success ACK is delivered at the dialog layer, regardless of branch.
	}
	event, hold := record.claimReceiveLocked(in)
	e.mu.Unlock()
	record.deliverReceive(event, hold)
	return true
}

// Transaction keys already correlate the Via and method. An attached server
// dialog also needs the registered request identity before accepting input
// into the response route and dialog state.
func (r *transactionRecord) matchesServerDialogRequestLocked(message *sip.Message) bool {
	d := r.dialog
	if d == nil || r.Identity.Key.Role() != TransactionServer || message.Method().Kind() == sip.MethodAck {
		return true
	}
	if d.initialTx != r {
		key, err := dialogMessageKey(message)
		sequence, _, seqErr := transaction.CSeq(message, true)
		return err == nil && seqErr == nil && key == d.Info.Key && sequence == r.Identity.CSeq
	}
	if r.initialServerNotifierLocked() {
		return r.matchesInitialNotifier(message)
	}
	key, _, sequence, err := dialog.InviteIdentity(message)
	return err == nil && sequence == d.InitialCSeq && key.CallID == d.Info.Key.CallID &&
		key.LocalTag == d.Info.Key.RemoteTag && key.RemoteTag == ""
}

func (r *transactionRecord) matchesServerACKDialogLocked(message *sip.Message, sequence uint32) bool {
	if r.dialog == nil {
		return true
	}
	key, err := dialogMessageKey(message)
	return err == nil && key == r.dialog.Info.Key && sequence == r.Identity.CSeq
}

func (r *transactionRecord) claimReceiveLocked(in *ReceiveContext) (TransactionEvent, lifetime.Ref) {
	return r.beginReceiveLocked(in), r.claimEventLaneLocked()
}

func (r *transactionRecord) beginReceiveLocked(in *ReceiveContext) TransactionEvent {
	previous := r.BeginReceive(in.message.IsRequest())
	if previous == TransactionNull && in.message.IsRequest() && r.IsInviteServer() {
		key, _, sequence, err := dialog.InviteIdentity(in.message)
		r.inviteServer.initialRequestMatched = err == nil && sequence == r.Identity.CSeq &&
			key.CallID == r.Identity.Merge.CallID && key.LocalTag == r.inviteServer.requestFromTag && key.RemoteTag == ""
	}
	return TransactionEvent{Kind: TransactionReceive, Previous: previous, State: r.Phase.State, StatusCode: in.message.StatusCode(), Receive: in}
}

func (r *transactionRecord) deliverReceive(event TransactionEvent, hold lifetime.Ref) {
	defer r.releaseEventLane(hold)
	r.deliverReceiveInLane(event)
}

func (r *transactionRecord) deliverReceiveInLane(event TransactionEvent) {
	in := event.Receive
	if !in.message.IsRequest() && (!r.acceptsForwardResponse(in.message) ||
		r.acceptResponse != nil && !r.acceptResponse(in.message)) {
		return
	}
	in.transaction = r.borrowed
	defer func() { in.transaction = nil }()
	if r.IsInviteClient() {
		r.receiveInviteClient(event)
	} else if r.IsInviteServer() {
		r.receiveInviteServer(event)
	} else if r.Identity.Key.Role() == TransactionClient {
		r.receiveNonInviteClient(event)
	} else {
		r.receiveNonInviteServer(event)
	}
}

// Terminate removes this transaction from lookup and synchronously delivers
// its Terminated and Destroyed events with the supplied local status. Call
// it outside this transaction's owner callbacks. No SIP message is sent.
func (tx *Transaction) Terminate(status int) error {
	const action = "terminate SIP transaction"
	if tx == nil || tx.record == nil {
		return endpointError(action, "", ErrInvalidTransaction)
	}
	return endpointError(action, "", tx.record.terminate(status))
}

// TerminateAfter schedules one local retirement with a positive delay. The
// transaction remains searchable until retirement commits. An owner may
// schedule retirement during its callback. Another pending retirement or a
// retired transaction returns ErrTransactionState.
func (tx *Transaction) TerminateAfter(delay time.Duration, status int) error {
	const action = "schedule SIP transaction termination"
	return endpointError(action, "", tx.terminateAfter(delay, status, false))
}

// TerminateUnansweredAfter schedules local retirement of an unanswered server
// transaction. A zero delay retires immediately without a timer or defers until
// the current event lane releases. An owner may call it during a callback.
// A final response completed before retirement preserves the transaction and
// its normal replay lifetime. A pending retirement or a transaction that has
// already answered or retired returns ErrTransactionState. Client transactions
// and negative delays return ErrInvalidTransaction.
func (tx *Transaction) TerminateUnansweredAfter(delay time.Duration, status int) error {
	const action = "schedule unanswered SIP transaction termination"
	return endpointError(action, "", tx.terminateAfter(delay, status, true))
}

func (tx *Transaction) terminateAfter(delay time.Duration, status int, unanswered bool) error {
	if tx == nil || tx.record == nil || delay < 0 || (delay == 0 && !unanswered) {
		return ErrInvalidTransaction
	}
	r := tx.record
	if unanswered && r.Identity.Key.Role() != TransactionServer {
		return ErrInvalidTransaction
	}
	e := r.endpoint
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return ErrEndpointClosed
	}
	if !r.registration.Valid() || r.retirementScheduledLocked() || (unanswered && !r.unansweredServerLocked()) {
		e.mu.Unlock()
		return ErrTransactionState
	}
	if delay == 0 {
		retirement := r.claimOrDeferRetirementLocked(TransactionLocalTermination, status, unanswered)
		e.mu.Unlock()
		if retirement.record != nil {
			retirement.deliver()
		}
		return nil
	}
	scheduled := e.timers.Schedule(&r.retirement, delay, &r.resource, func(*scheduler.Scheduler, *scheduler.Entry) {
		r.expireRetirement(status, unanswered)
	})
	e.mu.Unlock()
	if !scheduled {
		return ErrEndpointCapacity
	}
	return nil
}

// retirementScheduledLocked includes deadlines handed to the event lane.
// The scheduler no longer counts a handed-off retirement as pending.
func (r *transactionRecord) retirementScheduledLocked() bool {
	if r.Lane.Retiring() {
		return true
	}
	return r.retirement.InUse()
}

func (r *transactionRecord) terminate(status int) error {
	e := r.endpoint
	e.mu.Lock()
	if err := r.waitEventLaneLocked(); err != nil {
		e.mu.Unlock()
		return err
	}
	retirement := r.claimRetirementLocked(TransactionLocalTermination, status)
	e.mu.Unlock()
	retirement.deliver()
	return nil
}

func (r *transactionRecord) unansweredServerLocked() bool {
	return r.Phase.Unanswered()
}

func (r *transactionRecord) expireRetirement(status int, unanswered bool) {
	e := r.endpoint
	e.mu.Lock()
	if e.closing || !r.registration.Valid() || (unanswered && !r.unansweredServerLocked()) {
		e.mu.Unlock()
		return
	}
	retirement := r.claimOrDeferRetirementLocked(TransactionTimerTermination, status, unanswered)
	e.mu.Unlock()
	if retirement.record != nil {
		retirement.deliver()
	}
}

func (r *transactionRecord) claimOrDeferRetirementLocked(kind TransactionEventKind, status int, unanswered bool) transactionRetirement {
	if r.Lane.Active() {
		// The current lane's release claims retirement while registration
		// still pins the record.
		r.Lane.DeferRetirement(transaction.Retirement{Kind: kind, Status: status, Unanswered: unanswered})
		return transactionRetirement{}
	}
	return r.claimRetirementLocked(kind, status)
}

type transactionRetirement struct {
	record       *transactionRecord
	event        TransactionEvent
	hold         lifetime.Ref
	registration lifetime.Ref
}

func (r *transactionRecord) claimRetirementLocked(kind TransactionEventKind, status int) transactionRetirement {
	retirement := r.removeInLaneLocked(kind, status, nil)
	retirement.hold = r.claimEventLaneLocked()
	return retirement
}

func (r *transactionRecord) removeInLaneLocked(kind TransactionEventKind, status int, err error) transactionRetirement {
	registration := r.endpoint.removeTransactionLocked(r)
	previous := r.Phase.Transition(TransactionTerminated, status)
	r.retireEarlyDialogsLocked()
	return transactionRetirement{
		record: r, registration: registration,
		event: TransactionEvent{Kind: kind, Previous: previous, State: TransactionTerminated, StatusCode: status, Err: err},
	}
}

func (retirement transactionRetirement) deliver() {
	r := retirement.record
	if retirement.hold.Valid() {
		defer r.releaseEventLane(retirement.hold)
	}
	defer retirement.registration.Release()
	defer retirement.destroy()
	r.endpoint.timers.Cancel(&r.retirement)
	r.cleanupProtocol()
	r.recordTransactionDiagnostic(retirement.event)
	if r.owner != nil {
		r.owner(r.borrowed, retirement.event)
	}
}

func (r *transactionRecord) retireInLane(kind TransactionEventKind, status int, err error) {
	e := r.endpoint
	e.mu.Lock()
	if !r.registration.Valid() {
		e.mu.Unlock()
		return
	}
	retirement := r.removeInLaneLocked(kind, status, err)
	e.mu.Unlock()
	retirement.deliver()
}

func (r *transactionRecord) reportTransaction(kind TransactionEventKind, next TransactionState, status int, in *ReceiveContext, err error) {
	r.reportTransactionEvent(TransactionEvent{Kind: kind, State: next, StatusCode: status, Receive: in, Err: err})
}

func (r *transactionRecord) reportTransactionEvent(event TransactionEvent) {
	r.reportTransactionEventBeforeOwner(event, nil)
}

func (r *transactionRecord) reportTransactionEventBeforeOwner(event TransactionEvent, beforeOwner func()) {
	e := r.endpoint
	e.mu.Lock()
	event.Previous = r.Phase.Transition(event.State, event.StatusCode)
	e.mu.Unlock()
	r.recordTransactionDiagnostic(event)
	if beforeOwner != nil {
		beforeOwner()
	}
	if r.owner != nil {
		r.owner(r.borrowed, event)
	}
}

func (retirement transactionRetirement) destroy() {
	r := retirement.record
	e := r.endpoint
	e.mu.Lock()
	r.Phase.State = TransactionDestroyed
	owner := r.owner
	r.owner = nil
	hasDialog := r.dialog != nil
	e.mu.Unlock()
	if hasDialog {
		defer r.releaseDialogHolds()
	}
	if owner != nil {
		event := retirement.event
		event.Previous, event.State = TransactionTerminated, TransactionDestroyed
		owner(r.borrowed, event)
	}
}

func (r *transactionRecord) retireEarlyDialogsLocked() {
	if d := r.dialog; d != nil && d.initialTx == r && (d.Info.State == DialogEarly ||
		(r.IsInviteServer() && d.Info.State == DialogInitial)) {
		d.terminateLocked()
		r.recordDialogTransitionLocked(d, r.Phase.Status)
	}
	for _, d := range r.dialogForks {
		if d.record.Info.State == DialogEarly {
			d.record.terminateLocked()
			r.recordDialogTransitionLocked(d.record, r.Phase.Status)
		}
	}
}

func (r *transactionRecord) releaseDialogHolds() {
	e := r.endpoint
	e.mu.Lock()
	hold, forks := r.dialogHold, r.dialogForks
	if r.dialog != nil && r.dialog.initialTx == r {
		r.dialog.initialTx = nil
	}
	for _, fork := range forks {
		if fork.record.initialTx == r {
			fork.record.initialTx = nil
		}
	}
	r.dialog, r.dialogHold, r.dialogForks = nil, nil, nil
	e.mu.Unlock()
	if hold != nil {
		hold.Release()
	}
	for _, fork := range forks {
		fork.Release()
	}
}

func (r *transactionRecord) waitEventLaneLocked() error {
	e := r.endpoint
	for r.Lane.Active() && !e.closing && r.registration.Valid() {
		e.changed.Wait()
	}
	if e.closing {
		return ErrEndpointClosed
	}
	if !r.registration.Valid() {
		return ErrTransactionState
	}
	return nil
}

func (r *transactionRecord) claimEventLaneLocked() lifetime.Ref {
	hold, _ := r.resource.Retain("transaction event")
	r.Lane.Claim()
	r.endpoint.transactions.callbacks++
	return hold
}

func (r *transactionRecord) releaseEventLane(hold lifetime.Ref) {
	r.releaseEventLaneTo(hold, nil)
}

// A synchronous child operation can release its lane while the caller still
// owns its lane. Defer those records to that outer lane.
func (r *transactionRecord) releaseEventLaneTo(hold lifetime.Ref, outer *transactionRecord) {
	e := r.endpoint
	released := false
	var after func()
	var diagnostics []transactionDiagnostic
	defer func() {
		if !released {
			// A callback may panic or call Goexit.
			e.mu.Lock()
			diagnostics = r.takeDiagnostics()
			after = r.endEventLaneLocked(hold)
			e.mu.Unlock()
		}
		defer func() {
			if outer == nil {
				e.emitTransactionDiagnostics(diagnostics)
			} else {
				outer.emitAfterActiveLane(diagnostics)
			}
		}()
		if after != nil {
			// An admitted successor still owns its lane. Settle that work
			// before letting this transaction's diagnostic reach a writer.
			after()
		}
	}()
	for {
		e.mu.Lock()
		action := r.nextProtocolActionLocked()
		if action == nil {
			diagnostics = r.takeDiagnostics()
			after = r.endEventLaneLocked(hold)
			released = true
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()
		action()
	}
}

func (r *transactionRecord) endEventLaneLocked(hold lifetime.Ref) func() {
	e := r.endpoint
	after := r.afterEventLane
	r.afterEventLane = nil
	r.outerEventLane = nil
	r.server.dnsDiagnostics = nil
	// Transaction references have no finalizers. Drop the event's
	// diagnostic entry before Close can observe the lane as idle.
	hold.Release()
	r.Lane.Release()
	e.transactions.callbacks--
	e.changed.Broadcast()
	return after
}

func (r *transactionRecord) nextProtocolActionLocked() func() {
	if r.endpoint.closing || !r.registration.Valid() {
		return nil
	}
	retire, timer, run := r.Lane.Next(r.unansweredServerLocked())
	if retire.Kind != 0 {
		retirement := r.removeInLaneLocked(retire.Kind, retire.Status, nil)
		return retirement.deliver
	}
	if timer {
		return r.expireProtocolInLane
	}
	return run
}

func (r *transactionRecord) queueProtocolAction(run, discard func()) {
	r.queueProtocolActionTo(nil, run, discard)
}

// queueProtocolActionTo associates a synchronous child action with its caller's
// active lane. Work queued behind an existing owner runs independently.
func (r *transactionRecord) queueProtocolActionTo(outer *transactionRecord, run, discard func()) {
	e := r.endpoint
	e.mu.Lock()
	switch {
	case e.closing || !r.registration.Valid():
		e.mu.Unlock()
		if discard != nil {
			discard()
		}
	case r.Lane.Active():
		r.Lane.Enqueue(transaction.Action{Run: run, Discard: discard})
		e.mu.Unlock()
	default:
		if outer != nil && (outer.endpoint != e || !outer.Lane.Active()) {
			outer = nil
		}
		hold := r.claimEventLaneLocked()
		r.outerEventLane = outer
		e.mu.Unlock()
		defer r.releaseEventLaneTo(hold, outer)
		run()
	}
}

func (r *transactionRecord) armProtocolLocked(deadline time.Time) bool {
	e := r.endpoint
	e.timers.Cancel(&r.protocolTimer)
	generation := r.Lane.ResetTimer()
	if deadline.IsZero() {
		return true
	}
	return e.timers.Schedule(&r.protocolTimer, max(0, time.Until(deadline)), &r.resource, func(*scheduler.Scheduler, *scheduler.Entry) {
		r.expireProtocol(generation)
	})
}

func (r *transactionRecord) expireProtocol(generation uint64) {
	e := r.endpoint
	e.mu.Lock()
	if e.closing || !r.registration.Valid() || generation != r.Lane.Generation() {
		e.mu.Unlock()
		return
	}
	if r.Lane.Active() {
		r.Lane.DeferTimer()
		e.mu.Unlock()
		return
	}
	hold := r.claimEventLaneLocked()
	e.mu.Unlock()
	defer r.releaseEventLane(hold)
	r.expireProtocolInLane()
}

func (r *transactionRecord) expireProtocolInLane() {
	now := time.Now()
	if r.IsInviteClient() {
		r.expireInviteClient(now)
	} else if r.IsInviteServer() {
		r.expireInviteServer(now)
	} else if r.Identity.Key.Role() == TransactionClient {
		r.expireNonInviteClient(now)
	} else {
		r.expireNonInviteServer(now)
	}
}

func (r *transactionRecord) cleanupProtocol() {
	e := r.endpoint
	e.mu.Lock()
	r.armProtocolLocked(time.Time{})
	actions := r.Lane.TakeActions()
	e.mu.Unlock()
	if r.IsInviteClient() {
		r.cleanupInviteClient()
	} else if r.IsInviteServer() {
		r.cleanupInviteServer()
	} else if r.Identity.Key.Role() == TransactionClient {
		r.cleanupNonInviteClient()
	} else {
		r.cleanupServerTransport()
	}
	for _, action := range actions {
		if action.Discard != nil {
			action.Discard()
		}
	}
}

// closeTransactions runs after timer cancellation and joins callbacks claimed
// before endpoint admission closed. Each remaining entry has one shutdown.
func (e *Endpoint) closeTransactions() {
	e.mu.Lock()
	for e.transactions.callbacks != 0 {
		e.changed.Wait()
	}
	// Admission is already closed, so only this loop can now remove entries.
	for record := range e.transactions.Entries() {
		status := 0
		if record.Identity.Method.Kind() == sip.MethodInvite &&
			(record.Phase.State == TransactionCompleted || record.Phase.State == TransactionAccepted || record.Phase.State == TransactionConfirmed) {
			status = record.Phase.Status
		}
		retirement := record.claimRetirementLocked(TransactionEndpointShutdown, status)
		e.mu.Unlock()
		retirement.deliver()
		e.mu.Lock()
	}
	e.mu.Unlock()
}
