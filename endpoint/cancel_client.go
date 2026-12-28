package endpoint

import (
	"context"
	"errors"
	"time"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// ErrInviteCancelled identifies a local INVITE retirement after a sent
// CANCEL and no INVITE final within 64 times the INVITE transaction's T1.
var ErrInviteCancelled = errors.New("SIP INVITE canceled without a final response")

// PrepareCancel copies the original wire INVITE into one independently owned,
// unsent CANCEL. The client INVITE must be Calling or Proceeding. Release the
// returned reference if it stays unsent. Submit it through StartCancel when
// eligible. The submission rule applies to retained references as well.
func (tx *Transaction) PrepareCancel() (*SendContext, error) {
	const op = "prepare SIP CANCEL"
	if tx == nil || tx.record == nil || !tx.record.IsInviteClient() {
		return nil, endpointError(op, "", ErrInvalidTransaction)
	}
	r := tx.record
	sent, err := r.holdCancelInvite(true)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	defer sent.releaseUse()
	message, err := transaction.BuildInviteCancel(sent.wire)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	out := newSendContext(r.endpoint, message)
	out.shared.derivedCancel = true
	out.destination = sent.peer
	return out, nil
}

// StartCancel submits the prepared CANCEL in its own non-INVITE client
// transaction. The matching INVITE must still be Proceeding. This can be
// called during its provisional response callback. Serialize access to out
// through the call. Rejection preserves out. Admission transfers it and
// returns an owned transaction. Local delivery failures after admission
// reach the CANCEL owner, which may run before this call returns.
// Transmit hooks must defer synchronous changes to the CANCEL transaction
// until the hook returns.
// EnableHiddenRoutes and DisableRPort have no effect on the inherited flow.
func (tx *Transaction) StartCancel(ctx context.Context, out *SendContext, options TransactionClientOptions, owner TransactionHandler) (*Transaction, error) {
	const op = "send SIP CANCEL"
	if tx == nil || tx.record == nil || !tx.record.IsInviteClient() || ctx == nil ||
		!out.live() || !out.ref.Valid() || out.view != nil || options.MaxRetransmissions < 0 {
		return nil, endpointError(op, "", ErrInvalidTransaction)
	}
	cancel, err := tx.record.startCancel(ctx, out, options, owner)
	return cancel, endpointError(op, "", err)
}

// CancelDelivered reports whether this client INVITE's CANCEL completed its
// first local write successfully or received a matching response. The result
// remains available through retirement on a retained INVITE transaction.
// A non-INVITE or invalid handle returns false.
func (tx *Transaction) CancelDelivered() bool {
	if tx == nil || tx.record == nil || !tx.record.IsInviteClient() {
		return false
	}
	r := tx.record
	r.endpoint.mu.Lock()
	defer r.endpoint.mu.Unlock()
	return r.invite.cancelDelivered
}

func (r *transactionRecord) holdCancelInvite(preparing bool) (*transactionReplay, error) {
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, ErrEndpointClosed
	}
	if !r.registration.Valid() {
		return nil, ErrTransactionState
	}
	if preparing {
		if r.Phase.State != TransactionCalling && r.Phase.State != TransactionProceeding {
			return nil, ErrTransactionState
		}
	} else if err := r.checkCancelAdmissionLocked(nil); err != nil {
		return nil, err
	}
	sent := r.invite.sent
	if sent == nil {
		return nil, ErrTransactionState
	}
	sent.refs.Add(1)
	return sent, nil
}

func (r *transactionRecord) checkCancelAdmissionLocked(attempt *transactionRecord) error {
	if r.endpoint.closing {
		return ErrEndpointClosed
	}
	if !r.registration.Valid() || r.Phase.State != TransactionProceeding ||
		r.invite.cancelAttempt != attempt || r.invite.cancelDelivered {
		return ErrTransactionState
	}
	return nil
}

func (r *transactionRecord) startCancel(ctx context.Context, out *SendContext, options TransactionClientOptions, owner TransactionHandler) (*Transaction, error) {
	caller, err := r.endpoint.captureDiagnosticTransactionSendContext(ctx)
	if err != nil {
		return nil, err
	}
	sent, err := r.holdCancelInvite(false)
	if err != nil {
		return nil, err
	}
	defer sent.releaseUse()
	expected, err := transaction.BuildInviteCancel(sent.wire)
	if err != nil {
		return nil, err
	}
	if err := transaction.ValidateInviteCancel(out.Message(), expected); err != nil {
		return nil, err
	}
	identity, stageVia, err := clientTransactionIdentityFor(out.Message(), false)
	if err != nil || stageVia {
		return nil, ErrInvalidTransaction
	}
	held, peer, err := r.holdClientTransactionTransport(sent.transport, sent.peer)
	if err != nil {
		return nil, err
	}
	cancel, lane, err := r.reserveCancelClient(identity, owner)
	if err != nil {
		held.Release()
		return nil, err
	}
	child := cancel.record
	defer child.releaseEventLaneTo(lane, r)
	child.setDiagnosticTrace(caller.trace)
	returned := false
	defer func() {
		if !returned {
			r.discardUnsentCancelClient(cancel)
		}
	}()
	openContext := func() (context.Context, context.CancelFunc) {
		return caller.start(r.endpoint.statelessContext)
	}
	write := nonInviteClientWrite{
		guards: transactionSendGuards{
			message: transaction.ValidateCancelContent,
			wire: func(wire []byte) error {
				message, err := sip.Parse(wire)
				if err != nil {
					return ErrInvalidTransaction
				}
				return transaction.ValidateInviteCancel(message, expected)
			},
			admitLocked: func() error { return r.checkCancelAdmissionLocked(child) },
		},
		settled: func(result TransportSendResult) { r.finishCancelWrite(child, result) },
	}
	if _, _, err := child.sendNonInviteClientPrepared(openContext, out, held, peer, options, nil, write); err != nil {
		return nil, err
	}
	returned = true
	return cancel, nil
}

func (r *transactionRecord) reserveCancelClient(identity transactionIdentity, owner TransactionHandler) (*Transaction, lifetime.Ref, error) {
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := r.checkCancelAdmissionLocked(nil); err != nil {
		return nil, lifetime.Ref{}, err
	}
	cancel, err := e.registerTransactionLocked(identity, owner, nil)
	if err != nil {
		return nil, lifetime.Ref{}, err
	}
	r.invite.cancelAttempt = cancel.record
	return cancel, cancel.record.claimEventLaneLocked(), nil
}

func (r *transactionRecord) discardUnsentCancelClient(cancel *Transaction) {
	defer cancel.Release()
	e := r.endpoint
	child := cancel.record
	e.mu.Lock()
	if child.Phase.State != TransactionNull {
		e.mu.Unlock()
		return
	}
	if r.invite.cancelAttempt == child {
		r.invite.cancelAttempt = nil
	}
	registration := e.removeTransactionLocked(child)
	child.Phase.State, child.owner = TransactionDestroyed, nil
	e.mu.Unlock()
	// The temporary registration is visible to hooks. A scoped observer can
	// have scheduled local retirement before the transport refused the send.
	e.timers.Cancel(&child.retirement)
	registration.Release()
}

func (r *transactionRecord) finishCancelWrite(attempt *transactionRecord, result TransportSendResult) {
	e := r.endpoint
	e.mu.Lock()
	client := &r.invite
	// A final can clear the active CANCEL reservation before a concurrent
	// successful write settles. Preserve the observed delivery in that case.
	if result.Err == nil {
		client.cancelDelivered = true
	}
	if client.cancelAttempt != attempt {
		e.mu.Unlock()
		return
	}
	client.cancelAttempt = nil
	if result.Err != nil || e.closing || r.Phase.State != TransactionProceeding || !r.registration.Valid() {
		e.mu.Unlock()
		return
	}
	previous := client.ActiveDeadline()
	client.CancelAt = time.Now().Add(64 * r.timerProfile.T1)
	deadline := client.ActiveDeadline()
	if deadline.Equal(previous) || r.armProtocolLocked(deadline) {
		e.mu.Unlock()
		return
	}
	generation := r.Lane.Generation()
	e.mu.Unlock()
	r.queueProtocolAction(func() { r.failInviteProceedingTimer(generation) }, nil)
}
