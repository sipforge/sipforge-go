package endpoint

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"time"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// InviteClientOptions configures a directly sent client INVITE.
type InviteClientOptions struct {
	// OnResponse runs after the transaction publishes the state and status of
	// the delivered response and before the owner sees the same event. Both
	// arguments are borrowed for the call. Follow the calling constraints of
	// TransactionHandler.
	OnResponse func(*Transaction, *ReceiveContext)
	// EnableHiddenRoutes enables the compatibility rule for URI hide.
	EnableHiddenRoutes bool
	// DisableRPort omits rport on the new top Via for UDP.
	DisableRPort bool
	// UseConfiguredTimeouts uses TD for Timer B and UDP Timer D.
	// Timer M remains 64 times T1.
	UseConfiguredTimeouts bool
}

// The event lane owns response delivery and replays. The endpoint mutex
// synchronizes deadline controls with timer expiry and state changes.
type inviteClientState struct {
	transaction.InviteClientDeadlines
	onResponse      func(*Transaction, *ReceiveContext)
	sent            *transactionReplay
	ack             *transactionReplay
	cancelPending   context.CancelFunc
	confirmPending  func()
	cancelDelivered bool
	cancelAttempt   *transactionRecord
}

// SendInvite submits this client's initial INVITE over the selected endpoint
// transport. A zero peer uses the selected stream's peer. Rejection leaves
// out owned by the caller. Acceptance transfers one reference, including
// when the initial I/O is pending. The context applies to the initial write.
// The endpoint owns the SIP timers after admission. Call outside this
// transaction's callbacks and keep out and transport live through the call.
// The replay limit may temporarily charge both the INVITE and its failure
// ACK. A final event reports ErrEndpointCapacity if ACK preparation exceeds
// the limit. A matching repeated failure can retry the ACK while Completed.
func (tx *Transaction) SendInvite(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, options InviteClientOptions) (TransportSendResult, bool, error) {
	const op = "send SIP client INVITE"
	if tx == nil || tx.record == nil || !tx.record.IsInviteClient() || ctx == nil || !out.live() ||
		!out.ref.Valid() || out.view != nil || out.isDerivedCancel() || out.isDialogSuccessACK() {
		return TransportSendResult{}, false, endpointError(op, "", ErrInvalidTransaction)
	}
	result, pending, err := tx.record.sendInvite(ctx, out, transport, peer, options)
	return result, pending, endpointError(op, "", err)
}

func (r *transactionRecord) sendInvite(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, options InviteClientOptions) (TransportSendResult, bool, error) {
	var zero TransportSendResult
	if err := r.validateClientTransactionSequence(out.Message()); err != nil {
		return zero, false, err
	}
	if r.timerProfile.T1 > math.MaxInt64/64 {
		return zero, false, fmt.Errorf("%w: INVITE transaction deadline overflows time.Duration", ErrInvalidTransaction)
	}
	caller, err := r.endpoint.captureDiagnosticTransactionSendContext(ctx)
	if err != nil {
		return zero, false, err
	}
	lane, err := r.claimClientTransactionSend()
	if err != nil {
		return zero, false, err
	}
	defer r.releaseEventLane(lane)
	guards, err := r.inviteDialogSendGuards(out)
	if err != nil {
		return zero, false, err
	}
	held, peer, err := r.holdClientTransactionTransport(transport, peer)
	if err != nil {
		return zero, false, err
	}
	defer held.Release()
	return r.sendInviteInLane(caller, out, held, peer, options, guards)
}

func (r *transactionRecord) sendInviteInLane(caller transactionSendContext, out *SendContext, held *Transport, peer netip.AddrPort, options InviteClientOptions, guards transactionSendGuards) (TransportSendResult, bool, error) {
	r.setDiagnosticTrace(caller.trace)
	if err := r.prepareClientTransactionRequest(out, held, options.EnableHiddenRoutes, options.DisableRPort, nil); err != nil {
		return TransportSendResult{}, false, err
	}
	if out.shared.redirectInvite {
		var err error
		guards, err = guardRedirectInvite(out.Message(), guards)
		if err != nil {
			return TransportSendResult{}, false, err
		}
	}
	var destination *sip.URI
	guards = r.dialogClientRefreshGuards(out, guards, &destination)
	owned, stop := caller.start(r.endpoint.statelessContext)
	acceptedPending := false
	defer func() {
		if !acceptedPending {
			stop()
		}
	}()
	result, pending, replay, err := r.sendPreparedGuarded(owned, out, held, peer, true, guards, func(result TransportSendResult) {
		stop()
		if result.Err != nil {
			r.queueProtocolAction(func() { r.failInviteWrite(result.Err) }, nil)
		} else {
			r.confirmDialogRequestTarget(destination)
		}
	})
	if err != nil {
		r.endpoint.mu.Lock()
		r.releaseDialogClientRefreshLocked()
		r.endpoint.mu.Unlock()
		if r.endpoint.logger.Permits(LogDebug) {
			category := diagnosticErrorCategory(err)
			if category == "invalid_replacement" || category == "unsupported_extension" {
				r.recordDiagnostic(transactionDiagnostic{
					level: LogDebug, component: "transfer", operation: "send", message: "SIP replacement request rejected",
					category: category, generation: r.resource.Generation(), role: r.Identity.Key.Role(), terminal: true,
				})
			}
		}
		return result, pending, err
	}
	acceptedPending = pending
	var cancelPending context.CancelFunc
	var confirmPending func()
	if pending {
		cancelPending = stop
		if destination != nil {
			confirmPending = func() { r.confirmDialogRequestTarget(destination) }
		}
	} else if result.Err == nil {
		r.confirmDialogRequestTarget(destination)
	}
	r.beginInviteClient(held.Info().Datagram, replay, options, cancelPending, confirmPending, result.Err)
	return result, pending, nil
}

func (r *transactionRecord) beginInviteClient(unreliable bool, replay *transactionReplay, options InviteClientOptions, cancelPending context.CancelFunc, confirmPending func(), sendErr error) {
	now := time.Now()
	client := inviteClientState{
		onResponse: options.OnResponse, sent: replay, cancelPending: cancelPending, confirmPending: confirmPending,
	}
	client.Start(now, r.timerProfile, unreliable, options.UseConfiguredTimeouts)
	e := r.endpoint
	e.mu.Lock()
	r.invite = client
	armed := sendErr != nil || r.armProtocolLocked(client.ActiveDeadline())
	e.mu.Unlock()
	switch {
	case sendErr != nil:
		defer r.retireInLane(TransactionTransportFailure, 0, sendErr)
	case !armed:
		defer r.retireInLane(TransactionProtocolTimer, 0, ErrEndpointCapacity)
	}
	r.reportTransaction(TransactionTransmit, TransactionCalling, 0, nil, nil)
}

// StopInviteRetransmissions suppresses future periodic retransmissions while
// Calling. A retransmission already claimed by the event lane can finish.
// The original Calling deadline remains active. This control can be called
// from this transaction's notifications.
func (tx *Transaction) StopInviteRetransmissions() error {
	const op = "stop SIP INVITE retransmissions"
	if tx == nil || tx.record == nil || !tx.record.IsInviteClient() {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	r := tx.record
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return endpointError(op, "", ErrEndpointClosed)
	}
	if !r.registration.Valid() || r.Phase.State != TransactionCalling {
		return endpointError(op, "", ErrTransactionState)
	}
	// A scheduled A wake now checks B and arms its remaining interval.
	r.invite.RetransmitAt = time.Time{}
	return nil
}

// SetInviteProceedingTimeout sets or replaces a positive deadline measured
// from this call. The transaction must be in Proceeding. This control can
// be called from this transaction's notifications.
func (tx *Transaction) SetInviteProceedingTimeout(delay time.Duration) error {
	const op = "set SIP INVITE Proceeding timeout"
	if tx == nil || tx.record == nil || !tx.record.IsInviteClient() || delay <= 0 {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	return endpointError(op, "", tx.record.setInviteProceedingTimeout(delay))
}

func (r *transactionRecord) setInviteProceedingTimeout(delay time.Duration) error {
	e := r.endpoint
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return ErrEndpointClosed
	}
	if !r.registration.Valid() || r.Phase.State != TransactionProceeding {
		e.mu.Unlock()
		return ErrTransactionState
	}
	client := &r.invite
	previous := client.ActiveDeadline()
	old := client.TimeoutAt
	client.TimeoutAt = time.Now().Add(delay)
	deadline := client.ActiveDeadline()
	if deadline.Equal(previous) || r.armProtocolLocked(deadline) {
		e.mu.Unlock()
		return nil
	}
	client.TimeoutAt = old
	lost := !previous.IsZero() && !r.armProtocolLocked(previous)
	generation := r.Lane.Generation()
	e.mu.Unlock()
	if lost {
		r.queueProtocolAction(func() { r.failInviteProceedingTimer(generation) }, nil)
	}
	return ErrEndpointCapacity
}

func (r *transactionRecord) failInviteProceedingTimer(generation uint64) {
	e := r.endpoint
	e.mu.Lock()
	if r.Phase.State != TransactionProceeding || generation != r.Lane.Generation() {
		e.mu.Unlock()
		return
	}
	retirement := r.removeInLaneLocked(TransactionProtocolTimer, 0, ErrEndpointCapacity)
	e.mu.Unlock()
	retirement.deliver()
}

// RetirePendingInvite requests local retirement of a still-pending INVITE.
// The transaction lane rechecks the state before retiring. A final settled
// first, or a successful server final that crossed transport admission, wins.
// The request can be made from an owner callback.
func (tx *Transaction) RetirePendingInvite() error {
	const op = "retire pending SIP INVITE"
	if tx == nil || tx.record == nil || (!tx.record.IsInviteClient() && !tx.record.IsInviteServer()) {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	r := tx.record
	e := r.endpoint
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return endpointError(op, "", ErrEndpointClosed)
	}
	if !r.pendingInviteRetirementLocked() {
		e.mu.Unlock()
		return endpointError(op, "", ErrTransactionState)
	}
	if r.inviteRetirement {
		e.mu.Unlock()
		return nil
	}
	r.inviteRetirement = true
	e.mu.Unlock()
	r.queueProtocolAction(func() {
		e.mu.Lock()
		r.inviteRetirement = false
		if e.closing || !r.pendingInviteRetirementLocked() {
			e.mu.Unlock()
			return
		}
		retirement := r.removeInLaneLocked(TransactionLocalTermination, 0, nil)
		e.mu.Unlock()
		retirement.deliver()
	}, nil)
	return nil
}

func (r *transactionRecord) pendingInviteRetirementLocked() bool {
	if !r.registration.Valid() {
		return false
	}
	if r.IsInviteClient() {
		return r.Phase.AwaitingClientResponse()
	}
	return (r.Phase.State == TransactionTrying || r.Phase.State == TransactionProceeding) && !r.inviteServer.activeFinalAdmitted
}

func (r *transactionRecord) failInviteWrite(err error) {
	if r.Phase.AwaitingClientResponse() {
		r.retireInLane(TransactionTransportFailure, 0, err)
	}
}

func (r *transactionRecord) receiveInviteClient(event TransactionEvent) {
	status := event.StatusCode
	var match *matchedInviteDialogResponse
	if transaction.ClassifyInviteReply(r.Phase.State, status).Match() {
		var err error
		match, err = r.matchClientInviteDialogResponse(event.Receive)
		if err != nil {
			// The transaction key finds the candidate. A dialog INVITE also
			// requires its original request identity to settle that candidate.
			event.Err = err
			if r.owner != nil {
				r.owner(r.borrowed, event)
			}
			return
		}
		if confirm := r.invite.confirmPending; confirm != nil {
			r.invite.confirmPending = nil
			confirm()
		}
	}
	reply := transaction.ClassifyInviteReply(r.Phase.State, status)
	if reply.Retained() {
		r.receiveRetainedInviteResponse(event, match)
		return
	}
	switch reply {
	case transaction.InviteReplyProvisional:
		r.receiveInviteProvisional(event, match)
	case transaction.InviteReplySuccess:
		r.receiveInviteSuccess(event, match)
	case transaction.InviteReplyFailure:
		r.receiveInviteFailure(event, match)
	}
}

func (r *transactionRecord) matchClientInviteDialogResponse(in *ReceiveContext) (*matchedInviteDialogResponse, error) {
	e := r.endpoint
	e.mu.Lock()
	d := r.dialog
	if d == nil || d.initialTx == r {
		e.mu.Unlock()
		return r.matchInviteDialogResponse(in)
	}
	e.mu.Unlock()
	return nil, r.matchOrdinaryDialogResponse(in, d)
}

func (r *transactionRecord) receiveInviteProvisional(event TransactionEvent, match *matchedInviteDialogResponse) {
	e := r.endpoint
	e.mu.Lock()
	if r.Phase.State == TransactionCalling {
		r.invite.RetransmitAt, r.invite.TimeoutAt = time.Time{}, time.Time{}
		r.armProtocolLocked(time.Time{})
	}
	r.commitInviteResponseLocked(&event, TransactionProceeding)
	callback := r.invite.onResponse
	e.mu.Unlock()
	r.notifyInviteResponse(event, callback, match)
}

func (r *transactionRecord) receiveInviteSuccess(event TransactionEvent, match *matchedInviteDialogResponse) {
	var target *sip.URI
	if match == nil {
		target, _ = dialog.RefreshTarget(event.Receive.message)
	}
	e := r.endpoint
	e.mu.Lock()
	r.commitInviteResponseLocked(&event, TransactionAccepted)
	client := &r.invite
	local := r.releaseDialogClientRefreshLocked()
	r.commitInviteRefreshLocked(target, local)
	client.RetransmitAt, client.TimeoutAt = time.Time{}, time.Time{}
	client.CancelAt, client.cancelAttempt = time.Time{}, nil
	client.RetainUntil = time.Now().Add(64 * r.timerProfile.T1)
	var sent *transactionReplay
	if r.dialog == nil {
		sent, client.sent = client.sent, nil
	}
	callback := client.onResponse
	// A response can arrive before local stream settlement. The transport
	// owns the initial write and its completion stops the send context.
	client.cancelPending = nil
	armed := r.armProtocolLocked(client.RetainUntil)
	e.mu.Unlock()
	if !armed {
		defer r.retireInLane(TransactionProtocolTimer, event.StatusCode, ErrEndpointCapacity)
	}
	sent.release()
	r.notifyInviteResponse(event, callback, match)
}

func (r *transactionRecord) receiveInviteFailure(event TransactionEvent, match *matchedInviteDialogResponse) {
	e := r.endpoint
	e.mu.Lock()
	r.commitInviteResponseLocked(&event, TransactionCompleted)
	client := &r.invite
	r.releaseDialogClientRefreshLocked()
	callback := client.onResponse
	client.onResponse, client.cancelPending = nil, nil
	client.RetransmitAt, client.TimeoutAt = time.Time{}, time.Time{}
	client.CancelAt, client.cancelAttempt = time.Time{}, nil
	if client.FailureWait != 0 {
		client.RetainUntil = time.Now().Add(client.FailureWait)
	}
	armed := r.armProtocolLocked(client.RetainUntil)
	reliable := client.FailureWait == 0
	e.mu.Unlock()
	switch {
	case reliable:
		defer r.retireInLane(TransactionProtocolTimer, event.StatusCode, nil)
	case !armed:
		defer r.retireInLane(TransactionProtocolTimer, event.StatusCode, ErrEndpointCapacity)
	}
	event.Err = r.sendInviteFailureACK(event.Receive.Message())
	r.notifyInviteResponse(event, callback, match)
}

func (r *transactionRecord) receiveRetainedInviteResponse(event TransactionEvent, match *matchedInviteDialogResponse) {
	e := r.endpoint
	e.mu.Lock()
	client := &r.invite
	if client.RetentionExpired(time.Now()) {
		r.recordTransactionAction("timer", "SIP transaction retention expired", true)
		retirement := r.removeInLaneLocked(TransactionProtocolTimer, r.Phase.Status, nil)
		e.mu.Unlock()
		retirement.deliver()
		return
	}
	switch transaction.ClassifyInviteReply(r.Phase.State, event.StatusCode) {
	case transaction.InviteReplyFailureReplay:
		e.mu.Unlock()
		r.recordTransactionAction("replay", "SIP failure ACK replay requested", false)
		_ = r.sendInviteFailureACK(event.Receive.Message())
	case transaction.InviteReplySuccessReplay:
		r.commitInviteResponseLocked(&event, TransactionAccepted)
		callback := client.onResponse
		e.mu.Unlock()
		r.notifyInviteResponse(event, callback, match)
	default:
		e.mu.Unlock()
		r.recordTransactionAction("suppress", "SIP response ignored during retention", false)
	}
}

func (r *transactionRecord) commitInviteResponseLocked(event *TransactionEvent, state TransactionState) {
	event.Previous, event.State = r.Phase.State, state
	r.Phase.State, r.Phase.Status = state, event.StatusCode
}

func (r *transactionRecord) notifyInviteResponse(event TransactionEvent, callback func(*Transaction, *ReceiveContext), match *matchedInviteDialogResponse) {
	r.recordTransactionDiagnostic(event)
	in := event.Receive
	previous := in.dialog
	defer func() { in.dialog = previous }()
	if match != nil {
		branch, fork, err := r.observeInviteDialog(in, match)
		in.dialog = branch
		if err != nil {
			event.Err = errors.Join(event.Err, err)
		}
		if fork != nil {
			borrow := &Dialog{record: match.original}
			func() {
				previousFork := in.explicitInviteFork
				in.explicitInviteFork = true
				defer func() {
					in.explicitInviteFork = previousFork
					borrow.record = nil
				}()
				fork(borrow, in)
			}()
		}
	} else {
		r.endpoint.mu.Lock()
		in.dialog = r.dialog
		r.endpoint.mu.Unlock()
	}
	if callback != nil {
		callback(r.borrowed, event.Receive)
	}
	if r.owner != nil {
		r.owner(r.borrowed, event)
	}
}

func (r *transactionRecord) sendInviteFailureACK(final MessageView) error {
	client := &r.invite
	if client.ack == nil {
		ack, err := r.captureInviteFailureACK(client.sent, final)
		if err != nil {
			return err
		}
		client.ack = ack
		client.sent.release()
		client.sent = nil
	}
	result := client.ack.sendResponse(r.endpoint.statelessContext, func(TransportSendResult) {})
	return result.Err
}

func (r *transactionRecord) expireInviteClient(now time.Time) {
	e := r.endpoint
	e.mu.Lock()
	client := &r.invite
	action := client.OnTimer(r.Phase.State, now)
	switch r.Phase.State {
	case TransactionCompleted, TransactionAccepted:
		if action == transaction.ClientTimerRetire {
			r.recordTransactionAction("timer", "SIP transaction retention expired", true)
			retirement := r.removeInLaneLocked(TransactionProtocolTimer, r.Phase.Status, nil)
			e.mu.Unlock()
			retirement.deliver()
			return
		}
		deadline := client.RetainUntil
		armed := deadline.IsZero() || r.armProtocolLocked(deadline)
		e.mu.Unlock()
		if !armed {
			r.retireInLane(TransactionProtocolTimer, r.Phase.Status, ErrEndpointCapacity)
		}
	case TransactionCalling, TransactionProceeding:
		switch action {
		case transaction.ClientTimerCancel:
			retirement := r.removeInLaneLocked(TransactionProtocolTimer, 0, ErrInviteCancelled)
			e.mu.Unlock()
			retirement.deliver()
			return
		case transaction.ClientTimerTimeout:
			retirement := r.removeInLaneLocked(TransactionProtocolTimer, 408, ErrTransactionTimeout)
			e.mu.Unlock()
			retirement.deliver()
			return
		}
		replay := client.sent
		armed := r.armProtocolLocked(client.ActiveDeadline())
		e.mu.Unlock()
		if action == transaction.ClientTimerRetransmit {
			r.recordTransactionAction("retransmit", "SIP transaction request retransmitted", true)
			if result := replay.send(); result.Err != nil {
				r.failInviteWrite(result.Err)
				return
			}
		}
		if !armed {
			r.retireInLane(TransactionProtocolTimer, 0, ErrEndpointCapacity)
		}
	default:
		e.mu.Unlock()
	}
}

func (r *transactionRecord) cleanupInviteClient() {
	e := r.endpoint
	e.mu.Lock()
	client := r.invite
	r.releaseDialogClientRefreshLocked()
	r.invite = inviteClientState{cancelDelivered: client.cancelDelivered}
	e.mu.Unlock()
	if client.cancelPending != nil {
		client.cancelPending()
	}
	client.sent.release()
	client.ack.release()
}

// NewInviteFailureACK prepares an ACK for a matching 300–699 response to a
// sent INVITE. Supply the INVITE as transmitted, including its Via and routes.
// Keep both inputs valid for the duration of the call.
// The caller owns an unsent reference that is independent of both inputs.
func (e *Endpoint) NewInviteFailureACK(sent *sip.Message, failure MessageView) (*SendContext, error) {
	const op = "prepare SIP INVITE failure ACK"
	if err := e.prepareMessage(); err != nil {
		return nil, endpointError(op, "", err)
	}
	message, err := transaction.BuildInviteFailureACK(sent, failure)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	return newSendContext(e, message), nil
}

func (r *transactionRecord) captureInviteFailureACK(sent *transactionReplay, final MessageView) (*transactionReplay, error) {
	if sent == nil || len(sent.wire) == 0 {
		return nil, fmt.Errorf("%w: missing original INVITE wire message", ErrInvalidTransaction)
	}
	original, err := sip.Parse(sent.wire)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid original INVITE wire message", ErrInvalidTransaction)
	}
	message, err := transaction.BuildInviteFailureACK(original, final)
	if err != nil {
		return nil, err
	}
	e := r.endpoint
	charge, err := e.reserveTransportEncoding(nil, message)
	if err != nil {
		return nil, err
	}
	defer func() {
		e.mu.Lock()
		e.loopWork.bytes -= charge
		e.mu.Unlock()
	}()
	wire, err := encodeTransportMessage(message, charge)
	if err != nil {
		return nil, err
	}
	return r.captureTransactionReplay(sent.transport, sent.peer, wire)
}
