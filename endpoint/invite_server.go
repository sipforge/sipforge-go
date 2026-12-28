package endpoint

import (
	"context"
	"time"

	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// InviteServerOptions configures an INVITE server transaction.
type InviteServerOptions struct {
	// EarlyResponseGuaranteed indicates that the transaction user will
	// send a response within 200 ms. It suppresses automatic 100 Trying.
	EarlyResponseGuaranteed bool
	// UseConfiguredTimeouts selects TD for Timer H and reports local
	// status 408 on its expiry. Timer L remains 64 times T1.
	UseConfiguredTimeouts bool
}

// The endpoint mutex protects admission and deadlines. The event lane owns
// response attempts and owner notifications.
type inviteServerState struct {
	transaction.InviteServerDeadlines
	options                      InviteServerOptions
	requestFromTag               string
	initialRequestMatched        bool
	secureContact                bool
	automatic                    bool
	activeStatus                 int
	activeResponsePublished      bool
	activeFinalAdmitted          bool
	provisionalAdmissionRSeq     uint32
	localUpdateContactGeneration uint64
	managed                      bool
	waiting                      *serverResponse
	stopWaitingWatch             func() bool
	waitingScheduled             bool
	cancel                       inviteServerCancellation
}

// SendInviteResponse submits an owned INVITE server response using the
// route captured from the initial request. An admission error leaves out
// owned by the caller. A response supplied from an owner callback can be
// accepted pending. One response can wait behind an automatic attempt, a
// captured provisional already admitted to a stream, or a success already
// being sent in Accepted. Local delivery failures after
// acceptance are reported to the transaction owner. An immediate response
// can return ErrTransactionState while its dialog usage lane is busy.
func (tx *Transaction) SendInviteResponse(ctx context.Context, out *SendContext) (TransportSendResult, bool, error) {
	return tx.sendInviteResponse(ctx, out, nil, nil)
}

type inviteReplayCapture func(*InviteReplay, time.Time, TransactionTimers)

// SendInviteResponseWithReplay submits the first successful INVITE server
// response and transfers an owned wire replay to capture before notifying the
// transaction owner of Accepted. Capture also receives the original admission
// time and timer profile. It may run after this call returns for a queued
// send. A failed admission or a failed inline write does not invoke capture.
// The remaining ownership and completion rules match SendInviteResponse.
func (tx *Transaction) SendInviteResponseWithReplay(ctx context.Context, out *SendContext, capture func(*InviteReplay, time.Time, TransactionTimers)) (TransportSendResult, bool, error) {
	if capture == nil || !inviteSuccess(out.Message().StatusCode()) {
		return TransportSendResult{}, false, endpointError("send SIP INVITE response", "", ErrInvalidTransaction)
	}
	return tx.sendInviteResponse(ctx, out, capture, nil)
}

// SendInviteResponseWithReplayAndWriteConfirmation submits the first 2xx
// with the same ownership and replay contract as SendInviteResponseWithReplay.
// The written callback receives the time of the successful transport write
// once, after the transaction's transmit event. A queued stream write may
// publish Accepted and process its ACK before the write completes. Neither
// write failure nor transaction retirement invokes written. Both callbacks
// must be non-nil and follow the transaction handler's reentrancy rules.
func (tx *Transaction) SendInviteResponseWithReplayAndWriteConfirmation(ctx context.Context, out *SendContext, capture func(*InviteReplay, time.Time, TransactionTimers), written func(time.Time)) (TransportSendResult, bool, error) {
	if capture == nil || written == nil || !inviteSuccess(out.Message().StatusCode()) {
		return TransportSendResult{}, false, endpointError("send SIP INVITE response", "", ErrInvalidTransaction)
	}
	return tx.sendInviteResponse(ctx, out, capture, written)
}

// SendInviteProvisionalWithReplay submits one 101–199 response and transfers
// an owned wire replay before the transaction's transmit notification. The
// capture also receives the original admission time and transaction timers.
// It may run after this call returns for a queued response. Releasing the
// replay also stops duplicate-INVITE replay of this response. The remaining
// ownership and completion rules match SendInviteResponse.
func (tx *Transaction) SendInviteProvisionalWithReplay(ctx context.Context, out *SendContext, capture func(*InviteReplay, time.Time, TransactionTimers)) (TransportSendResult, bool, error) {
	if capture == nil || !inviteReplayProvisional(out.Message().StatusCode()) {
		return TransportSendResult{}, false, endpointError("send SIP INVITE provisional response", "", ErrInvalidTransaction)
	}
	return tx.sendInviteResponse(ctx, out, capture, nil)
}

// SendInviteProvisionalWithReplayAndWriteConfirmation submits a provisional
// response with the same replay and ownership contract as
// SendInviteProvisionalWithReplay. The written callback receives the time of
// the successful initial transport write. Write failure and retirement do
// not invoke it. Both callbacks follow transaction handler reentrancy rules.
func (tx *Transaction) SendInviteProvisionalWithReplayAndWriteConfirmation(ctx context.Context, out *SendContext, capture func(*InviteReplay, time.Time, TransactionTimers), written func(time.Time)) (TransportSendResult, bool, error) {
	if capture == nil || written == nil || !inviteReplayProvisional(out.Message().StatusCode()) {
		return TransportSendResult{}, false, endpointError("send SIP INVITE provisional response", "", ErrInvalidTransaction)
	}
	return tx.sendInviteResponse(ctx, out, capture, written)
}

func inviteReplayProvisional(status int) bool {
	return status > 100 && status < 200
}

// InviteProvisionalAdmissionPending reports whether the captured provisional
// response identified by rseq crossed transport admission and is still
// being published.
// The capture callback confirms the response and supplies its wire snapshot.
func (tx *Transaction) InviteProvisionalAdmissionPending(rseq uint32) bool {
	if tx == nil || tx.record == nil || !tx.record.IsInviteServer() || rseq == 0 {
		return false
	}
	r := tx.record
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.closing && r.registration.Valid() && r.inviteServer.provisionalAdmissionRSeq == rseq
}

func (r *transactionRecord) clearInviteProvisionalAdmission() {
	r.endpoint.mu.Lock()
	r.inviteServer.provisionalAdmissionRSeq = 0
	r.endpoint.mu.Unlock()
}

func (tx *Transaction) sendInviteResponse(ctx context.Context, out *SendContext, capture inviteReplayCapture, written func(time.Time)) (TransportSendResult, bool, error) {
	const op = "send SIP INVITE response"
	var zero TransportSendResult
	if tx == nil || tx.record == nil || !tx.record.IsInviteServer() || ctx == nil || !out.live() || !out.ref.Valid() || out.view != nil {
		return zero, false, endpointError(op, "", ErrInvalidTransaction)
	}
	r := tx.record
	message := out.Message()
	if err := r.validateServerResponse(message); err != nil {
		return zero, false, endpointError(op, "", err)
	}
	status := message.StatusCode()
	tag := responseToTag(message)
	captured, err := r.endpoint.captureDiagnosticTransactionSendContext(ctx)
	if err != nil {
		return zero, false, endpointError(op, "", err)
	}
	e := r.endpoint
	e.mu.Lock()
	if err := r.admitInviteResponseLocked(status); err != nil {
		e.mu.Unlock()
		return zero, false, endpointError(op, "", err)
	}
	if capture != nil && r.Phase.State == TransactionAccepted {
		e.mu.Unlock()
		return zero, false, endpointError(op, "", ErrTransactionState)
	}
	waiting := r.Lane.Active() || r.server.active
	if !waiting && !r.permitsInlineDialogResponseLocked() {
		e.mu.Unlock()
		return zero, false, endpointError(op, "", ErrTransactionState)
	}
	owned, cancel := captured.start(e.statelessContext)
	response := serverResponse{ctx: owned, cancel: cancel, done: owned.Done(), out: out, capture: capture, written: written, trace: captured.trace}
	if response.canceled() {
		e.mu.Unlock()
		defer response.stop()
		return zero, false, endpointError(op, "", signaling.Cause(response.ctx))
	}
	if err := r.prepareInviteResponseTagLocked(status, tag, waiting); err != nil {
		e.mu.Unlock()
		defer response.stop()
		return zero, false, endpointError(op, "", err)
	}
	if waiting {
		response.out = out.transfer("transaction response")
		r.inviteServer.waiting = &response
		r.inviteServer.stopWaitingWatch = context.AfterFunc(response.ctx, func() {
			r.queueProtocolAction(func() { r.cancelWaitingInviteResponse(&response) }, nil)
		})
		r.scheduleWaitingInviteResponseLocked()
		e.mu.Unlock()
		return zero, true, nil
	}
	lane := r.claimEventLaneLocked()
	r.claimInviteResponseLocked(response, status)
	e.mu.Unlock()
	defer r.releaseEventLane(lane)
	result, pending, err := r.startServerResponse(response, false)
	if err != nil {
		// The common direct-send path has cleared its active reservation.
		// A success retransmission may have accepted a later response
		// while this attempt was preparing its wire bytes.
		e.mu.Lock()
		r.inviteServer.activeStatus = 0
		r.rollbackInviteResponseTagLocked()
		r.scheduleWaitingInviteResponseLocked()
		r.scheduleInviteCancellationLocked()
		e.mu.Unlock()
		r.drainInviteRepeat()
	}
	return result, pending, endpointError(op, "", err)
}

func (r *transactionRecord) admitInviteResponseLocked(status int) error {
	if err := r.inviteResponseStateLocked(status); err != nil {
		return err
	}
	invite := &r.inviteServer
	if !transaction.CanQueueInviteResponse(r.Phase.State, transaction.InviteResponseQueue{
		Active:         r.server.active,
		Automatic:      invite.automatic,
		Published:      invite.activeResponsePublished,
		Waiting:        invite.waiting != nil,
		CancelReserved: invite.cancel.Reserved(),
		ActiveStatus:   invite.activeStatus,
	}) {
		return ErrTransactionState
	}
	return nil
}

func (r *transactionRecord) inviteResponseStateLocked(status int) error {
	if r.endpoint.closing {
		return ErrEndpointClosed
	}
	if !r.registration.Valid() || !r.server.ready {
		return ErrTransactionState
	}
	state := r.Phase.State
	var now time.Time
	if state == TransactionAccepted {
		now = time.Now()
	}
	if !transaction.CanSendInviteResponse(state, status, now, r.inviteServer.LDeadline) {
		return ErrTransactionState
	}
	return r.server.routeErr
}

func (r *transactionRecord) claimInviteResponseLocked(response serverResponse, status int) {
	r.server.active, r.server.activeCancel = true, response.cancel
	r.inviteServer.activeStatus = status
	r.inviteServer.activeFinalAdmitted = false
	r.inviteServer.provisionalAdmissionRSeq = 0
}

func (r *transactionRecord) scheduleWaitingInviteResponseLocked() {
	invite := &r.inviteServer
	if invite.waiting == nil || invite.waitingScheduled || r.server.active || r.endpoint.closing {
		return
	}
	invite.waitingScheduled = true
	// Until the action claims it, the waiting slot owns the response.
	// cleanupInviteServer releases that slot on retirement.
	response := invite.waiting
	r.Lane.Enqueue(transaction.Action{Run: func() { r.runWaitingInviteResponse(response) }})
}

func (r *transactionRecord) runWaitingInviteResponse(response *serverResponse) {
	e := r.endpoint
	e.mu.Lock()
	invite := &r.inviteServer
	if invite.waiting != response {
		e.mu.Unlock()
		return
	}
	stopWatch := invite.takeWaitingResponseLocked()
	status := response.out.Message().StatusCode()
	err := r.inviteResponseStateLocked(status)
	if err == nil && response.capture != nil && r.Phase.State == TransactionAccepted {
		err = ErrTransactionState
	}
	r.takeWaitingInviteResponseTagLocked(err == nil)
	if err == nil {
		r.claimInviteResponseLocked(*response, status)
	} else {
		r.scheduleInviteCancellationLocked()
	}
	e.mu.Unlock()
	stopWatch()
	if err == nil {
		// Completion reports the outcome of the accepted response.
		_, _, _ = r.startServerResponse(*response, true)
		return
	}
	response.discard()
}

func (r *transactionRecord) cancelWaitingInviteResponse(response *serverResponse) {
	e := r.endpoint
	e.mu.Lock()
	if r.inviteServer.waiting != response {
		e.mu.Unlock()
		return
	}
	r.inviteServer.takeWaitingResponseLocked()
	r.takeWaitingInviteResponseTagLocked(false)
	r.scheduleInviteCancellationLocked()
	event := TransactionEvent{
		Kind: TransactionTransportFailure, Previous: r.Phase.State, State: r.Phase.State,
		StatusCode: r.Phase.Status, AttemptedStatusCode: response.out.Message().StatusCode(),
	}
	e.mu.Unlock()
	event.Err = signaling.Cause(response.ctx)
	r.setDiagnosticTrace(response.trace)
	response.discard()
	defer r.drainInviteRepeat()
	r.notifyInviteServer(event)
}

func (s *inviteServerState) takeWaitingResponseLocked() func() bool {
	stopWatch := s.stopWaitingWatch
	s.waiting, s.stopWaitingWatch, s.waitingScheduled = nil, nil, false
	return stopWatch
}

func inviteSuccess(status int) bool {
	return status >= 200 && status < 300
}

func (r *transactionRecord) receiveInviteServer(event TransactionEvent) {
	method := event.Receive.message.Method().Kind()
	if event.Previous == TransactionNull && method == sip.MethodInvite {
		r.beginInviteServer(event)
		return
	}

	e := r.endpoint
	e.mu.Lock()
	status, err, expired := r.inviteServerExpiryLocked(time.Now())
	if expired {
		if err == nil {
			r.recordTransactionAction("timer", "SIP transaction retention expired", true)
		}
		retirement := r.removeInLaneLocked(TransactionProtocolTimer, status, err)
		e.mu.Unlock()
		retirement.deliver()
		return
	}
	state := r.Phase.State
	replay, wait := false, false
	if method == sip.MethodInvite && (state == TransactionProceeding || state == TransactionCompleted) {
		replay = r.server.replay != nil
		if !r.server.unreliable && (r.server.active || r.inviteServer.waiting != nil) {
			// A newer stream response is entitled to settle before the
			// duplicate selects the response to replay.
			r.server.repeatPending = true
			replay, wait = false, true
		}
	}
	e.mu.Unlock()

	switch {
	case method == sip.MethodAck && state == TransactionCompleted:
		r.confirmInviteServer(event)
	case method == sip.MethodAck && state == TransactionAccepted:
		r.notifyInviteServer(event)
	case replay:
		r.replayServerResponse(false)
	case method == sip.MethodInvite:
		r.recordDuplicateRequest(wait)
	case method == sip.MethodAck && state == TransactionConfirmed:
		r.recordTransactionAction("suppress", "SIP duplicate ACK suppressed", false)
	}
}

func (r *transactionRecord) drainInviteRepeat() {
	e := r.endpoint
	e.mu.Lock()
	server := &r.server
	if !server.repeatPending || server.active || r.inviteServer.waiting != nil {
		e.mu.Unlock()
		return
	}
	server.repeatPending = false
	eligible := server.replay != nil && (r.Phase.State == TransactionProceeding || r.Phase.State == TransactionCompleted)
	e.mu.Unlock()
	if eligible {
		r.replayServerResponse(false)
	}
}

func (r *transactionRecord) beginInviteServer(event TransactionEvent) {
	e := r.endpoint
	e.mu.Lock()
	prepared := r.server.ready
	e.mu.Unlock()
	if !prepared {
		r.prepareInviteServer(event.Receive)
	}
	e.mu.Lock()
	r.scheduleInviteCancellationLocked()
	e.mu.Unlock()
	r.notifyInviteServer(event)
}

// prepareInviteServer runs in the transaction lane. A dialog can send its
// automatic response before the first usage receives the request. Completion
// stays queued in the lane until the normal Trying notification has run.
func (r *transactionRecord) prepareInviteServer(in *ReceiveContext) {
	e := r.endpoint
	r.captureInviteCancellationTemplate(in)
	r.captureDialogServerRefresh(in)
	e.mu.Lock()
	automatic := !r.inviteServer.options.EarlyResponseGuaranteed
	if automatic {
		// Reserve the default response before route capture makes the
		// transaction available to callback and external senders.
		r.server.active = true
		r.inviteServer.automatic = true
		r.inviteServer.activeStatus = 100
	}
	e.mu.Unlock()
	routeErr := r.captureServerResponseRoute(in)
	if automatic {
		r.sendAutomaticInviteTrying(in, routeErr)
	}
}

func (r *transactionRecord) sendAutomaticInviteTrying(in *ReceiveContext, routeErr error) {
	e := r.endpoint
	var out *SendContext
	err := routeErr
	if err == nil {
		out, err = e.NewResponse(in, 100, "")
	}
	if err != nil {
		r.queueProtocolAction(func() {
			r.completeInviteServerResponse(100, time.Now(), TransportSendResult{Err: err}, nil, false)
		}, nil)
		return
	}
	e.mu.Lock()
	if e.closing || !r.registration.Valid() {
		e.mu.Unlock()
		out.Release()
		return
	}
	ctx, cancel := context.WithCancel(e.statelessContext)
	response := serverResponse{ctx: ctx, cancel: cancel, done: ctx.Done(), out: out, deferCompletion: true}
	r.claimInviteResponseLocked(response, 100)
	e.mu.Unlock()
	// Completion reports the outcome of the automatic response.
	_, _, _ = r.startServerResponse(response, true)
}

// A stream response can reach the peer before its local write callback.
// Publish its state and its one transmit event while this lane still owns
// admission, before a matching ACK or PRACK can overtake it.
func (r *transactionRecord) publishPendingInviteServerResponse(status int, now time.Time, replay *transactionReplay, beforeNotify func()) bool {
	if inviteReplayProvisional(status) {
		defer r.clearInviteProvisionalAdmission()
	}
	e := r.endpoint
	e.mu.Lock()
	if e.closing || !r.registration.Valid() ||
		(r.Phase.State != TransactionTrying && r.Phase.State != TransactionProceeding) {
		e.mu.Unlock()
		return false
	}
	event, old, armed := r.commitInviteServerResponseLocked(status, now, replay)
	event.TransmittedAt = time.Time{}
	r.inviteServer.activeResponsePublished = true
	var template *SendContext
	if status >= 200 {
		template = r.dropInviteCancellationTemplateLocked()
	}
	r.commitInviteResponseTagLocked()
	e.mu.Unlock()
	old.release()
	template.Release()
	if !armed {
		defer r.retireInLane(TransactionProtocolTimer, status, ErrEndpointCapacity)
	}
	if beforeNotify != nil {
		beforeNotify()
	}
	if inviteReplayProvisional(status) {
		r.clearInviteProvisionalAdmission()
	}
	r.notifyInviteServer(event)
	return true
}

func (r *transactionRecord) completeInviteServerResponse(status int, now time.Time, result TransportSendResult, replay *transactionReplay, published bool) {
	r.completeInviteServerResponseCaptured(status, now, result, replay, published, nil, nil)
}

func (r *transactionRecord) completeInviteServerResponseCaptured(status int, now time.Time, result TransportSendResult, replay *transactionReplay, published bool, capture inviteReplayCapture, written func(time.Time)) {
	defer r.drainInviteRepeat()
	if inviteReplayProvisional(status) {
		defer r.clearInviteProvisionalAdmission()
	}
	e := r.endpoint
	e.mu.Lock()
	// Publish commits before calling the owner. Its return value may never
	// reach the send path if that callback exits the goroutine.
	published = published || r.inviteServer.activeResponsePublished
	r.inviteServer.activeResponsePublished = false
	r.inviteServer.activeFinalAdmitted = false
	r.server.active, r.server.activeCancel = false, nil
	r.inviteServer.automatic, r.inviteServer.activeStatus = false, 0
	if r.inviteServer.cancel.CompleteSend() {
		r.pinInviteCancelTagLocked("")
	}
	if e.closing || !r.registration.Valid() {
		r.releaseDialogServerRefreshReservationLocked()
		r.rollbackInviteResponseTagLocked()
		e.mu.Unlock()
		replay.release()
		return
	}
	r.scheduleWaitingInviteResponseLocked()
	if result.Err != nil {
		r.releaseDialogServerRefreshReservationLocked()
		r.rollbackInviteResponseTagLocked()
		r.scheduleInviteCancellationLocked()
		var failed *transactionReplay
		if published && inviteReplayProvisional(status) {
			failed, r.server.replay = r.server.replay, nil
			r.server.repeatPending = false
			if failed != nil {
				failed.suppress.Store(true)
			}
		}
		event := TransactionEvent{
			Kind: TransactionTransportFailure, Previous: r.Phase.State, State: r.Phase.State,
			StatusCode: r.Phase.Status, AttemptedStatusCode: status, Err: result.Err,
		}
		e.mu.Unlock()
		failed.release()
		replay.release()
		r.notifyInviteServer(event)
		return
	}
	if published {
		var old *transactionReplay
		if r.Phase.State == TransactionCompleted {
			old, r.server.replay = r.server.replay, replay
			replay = nil
		}
		if inviteReplayProvisional(status) {
			r.scheduleInviteCancellationLocked()
		}
		e.mu.Unlock()
		old.release()
		replay.release()
		if written != nil {
			written(now)
		}
		return
	}
	var captured *transactionReplay
	var provisional *InviteReplay
	if capture != nil {
		if inviteReplayProvisional(status) && replay != nil {
			provisional = r.ownInviteProvisionalReplay(replay)
		} else {
			captured, replay = replay, nil
		}
	}
	event, old, armed := r.commitInviteServerResponseLocked(status, now, replay)
	var template *SendContext
	if status >= 200 {
		template = r.dropInviteCancellationTemplateLocked()
	} else {
		r.scheduleInviteCancellationLocked()
	}
	r.commitInviteResponseTagLocked()
	e.mu.Unlock()
	old.release()
	template.Release()
	if !armed {
		defer r.retireInLane(TransactionProtocolTimer, status, ErrEndpointCapacity)
	}
	if captured != nil {
		capture(&InviteReplay{wire: captured}, now, r.timerProfile)
	}
	if provisional != nil {
		capture(provisional, now, r.timerProfile)
		r.clearInviteProvisionalAdmission()
	}
	if written != nil {
		defer written(now)
	}
	r.notifyInviteServer(event)
}

func (r *transactionRecord) commitInviteServerResponseLocked(status int, now time.Time, replay *transactionReplay) (TransactionEvent, *transactionReplay, bool) {
	invite := &r.inviteServer
	old := r.server.replay
	r.server.replay = replay
	event := TransactionEvent{Kind: TransactionTransmit, Previous: r.Phase.State, StatusCode: status, TransmittedAt: now}
	switch {
	case status < 200:
		event.State = TransactionProceeding
		if r.serverRefresh.admitted {
			r.commitDialogServerRefreshLocked()
		}
	case inviteSuccess(status):
		event.State = TransactionAccepted
		if event.Previous != TransactionAccepted {
			invite.StartAccepted(now, r.timerProfile)
			r.commitDialogServerRefreshLocked()
		}
	default:
		event.State = TransactionCompleted
		invite.StartCompleted(now, r.timerProfile, r.server.unreliable, invite.options.UseConfiguredTimeouts)
	}
	r.Phase.State, r.Phase.Status = event.State, status
	r.commitServerDialogResponseLocked(status)
	armed := event.Previous == TransactionAccepted || r.armProtocolLocked(invite.Deadline())
	return event, old, armed
}

func (r *transactionRecord) confirmInviteServer(event TransactionEvent) {
	e := r.endpoint
	e.mu.Lock()
	invite := &r.inviteServer
	reliable := !r.server.unreliable
	invite.Confirm(time.Now(), r.timerProfile, !reliable)
	if reliable {
		// An ACK proves that the reliable response reached the peer.
		// Let its admitted write finish if settlement is still queued.
		r.server.activeCancel = nil
	}
	old := r.server.replay
	r.server.replay = nil
	r.server.repeatPending = false
	event.Previous, event.State, event.StatusCode = r.Phase.State, TransactionConfirmed, r.Phase.Status
	r.Phase.State = TransactionConfirmed
	armed := r.armProtocolLocked(invite.IDeadline)
	e.mu.Unlock()
	old.release()
	switch {
	case reliable:
		defer r.retireInLane(TransactionProtocolTimer, event.StatusCode, nil)
	case !armed:
		defer r.retireInLane(TransactionProtocolTimer, event.StatusCode, ErrEndpointCapacity)
	}
	r.notifyInviteServer(event)
}

func (r *transactionRecord) notifyInviteServer(event TransactionEvent) {
	r.recordTransactionDiagnostic(event)
	if r.owner != nil {
		r.owner(r.borrowed, event)
	}
}

func (r *transactionRecord) inviteServerExpiryLocked(now time.Time) (int, error, bool) {
	return r.inviteServerTimerOutcomeLocked(r.inviteServer.Expiry(r.Phase.State, now))
}

func (r *transactionRecord) inviteServerTimerOutcomeLocked(action transaction.ServerTimerAction) (int, error, bool) {
	switch action {
	case transaction.ServerTimerTimeout:
		if r.inviteServer.options.UseConfiguredTimeouts {
			return 408, ErrTransactionTimeout, true
		}
		return r.Phase.Status, ErrTransactionTimeout, true
	case transaction.ServerTimerRetire:
		return r.Phase.Status, nil, true
	}
	return 0, nil, false
}

func (r *transactionRecord) expireInviteServer(now time.Time) {
	e := r.endpoint
	e.mu.Lock()
	invite := &r.inviteServer
	action := invite.OnTimer(r.Phase.State, now, r.timerProfile.T2)
	status, err, expired := r.inviteServerTimerOutcomeLocked(action)
	if expired {
		if err == nil {
			r.recordTransactionAction("timer", "SIP transaction retention expired", true)
		}
		retirement := r.removeInLaneLocked(TransactionProtocolTimer, status, err)
		e.mu.Unlock()
		retirement.deliver()
		return
	}
	status = r.Phase.Status
	armed := r.armProtocolLocked(invite.Deadline())
	e.mu.Unlock()
	if !armed {
		defer r.retireInLane(TransactionProtocolTimer, status, ErrEndpointCapacity)
	}
	if action == transaction.ServerTimerRetransmit {
		r.replayServerResponse(true)
	}
}

func (r *transactionRecord) cleanupInviteServer() {
	e := r.endpoint
	e.mu.Lock()
	waiting, stopWatch := r.inviteServer.waiting, r.inviteServer.stopWaitingWatch
	template := r.dropInviteCancellationTemplateLocked()
	r.rollbackInviteResponseTagLocked()
	r.takeWaitingInviteResponseTagLocked(false)
	e.transactions.Charge(-r.inviteServer.cancel.tagCharge)
	r.inviteServer = inviteServerState{}
	e.mu.Unlock()
	template.Release()
	if waiting != nil {
		stopWatch()
		waiting.discard()
	}
	r.cleanupServerTransport()
}
