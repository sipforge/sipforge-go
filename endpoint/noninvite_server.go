package endpoint

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
	"github.com/sipforge/sipforge-go/transport"
)

// Endpoint.mu protects the server state. The transaction event lane owns
// transport attempts, state notifications and replay use.
type nonInviteServerState struct {
	serverResponseRoute
	transaction.NonInviteServerDeadlines
	notifierFromTag   string // The received spelling, fixed at registration.
	compositeReserved bool
	suppressTrying    bool
	active            bool
	activeCancel      context.CancelFunc
	activeCompletion  *serverResponseCompletion
	queued            bool
	finalCommitted    bool
	automatic         *SendContext
	automaticErr      error
	provisional       *serverResponse
	replay            *transactionReplay
	replayContext     context.Context
	cancelReplay      context.CancelFunc
	repeatPending     bool
	dnsDiagnostics    *logging.Deferred // One batch for the current event lane.
}

type serverResponseRoute struct {
	route       ResponseRoute
	flow        *Transport
	routeErr    error
	callID      string
	viaProtocol TransportType // Declared by the original top Via.
	ready       bool
	unreliable  bool
}

type serverResponse struct {
	serverResponseGuard
	ctx             context.Context
	cancel          context.CancelFunc
	done            <-chan struct{}
	out             *SendContext
	early           bool
	deferCompletion bool
	capture         inviteReplayCapture
	written         func(time.Time)
	completion      *serverResponseCompletion
	validate        func(MessageView) error
	trace           LogTraceContext
}

// ServerResponseOptions controls the completion of a non-INVITE response.
type ServerResponseOptions struct {
	// OnComplete runs once for an accepted response. A successful response
	// reports its actual write time. Failure reports a zero time and its
	// error. Native state is visible before OnComplete, and its corresponding
	// transaction event follows it. OnComplete follows the transaction owner's
	// reentrancy rules and may run before SendResponseWithOptions returns.
	OnComplete func(at time.Time, err error)
	// ValidateResponse optionally checks the final response after transmit
	// hooks and before encoding. The response is a read-only borrow for the
	// callback, which follows the transaction owner's reentrancy rules.
	ValidateResponse func(MessageView) error
}

type serverResponseCompletion struct {
	callback func(time.Time, error)
	result   atomic.Pointer[serverResponseResult]
	once     sync.Once
}

type serverResponseResult struct {
	at  time.Time
	err error
}

func (c *serverResponseCompletion) remember(at time.Time, err error) {
	if c == nil {
		return
	}
	if err != nil {
		at = time.Time{}
	}
	c.result.Store(&serverResponseResult{at, err})
}

func (c *serverResponseCompletion) finish(fallback error) {
	if c == nil {
		return
	}
	c.once.Do(func() {
		if result := c.result.Load(); result != nil {
			c.callback(result.at, result.err)
			return
		}
		c.callback(time.Time{}, fallback)
	})
}

type serverResponseGuard struct {
	expectedTag string
	admitLocked func() error
	onAdmission func(bool)
}

func (guard serverResponseGuard) settleAdmission(accepted bool) {
	if guard.onAdmission != nil {
		guard.onAdmission(accepted)
	}
}

func (response serverResponse) canceled() bool {
	return loopContextDone(response.done) || loopContextDone(signaling.CallerDone(response.ctx))
}

func (response serverResponse) stop() {
	if response.cancel != nil {
		response.cancel()
	}
}

func (response serverResponse) discard() {
	if response.completion != nil {
		cause := ErrTransactionState
		if err := context.Cause(response.ctx); err != nil {
			cause = err
		}
		defer response.completion.finish(cause)
	}
	defer response.settleAdmission(false)
	defer response.stop()
	response.out.Release()
}

// SendResponse submits an owned non-INVITE server response using the route
// captured from the initial request. An admission error leaves out owned by
// the caller. A send requested from this transaction's owner callback may be
// accepted pending and advances after the callback returns. An early UDP 100
// can be held pending until the Trying threshold. An immediate response can
// return ErrTransactionState while its dialog usage lane is busy. A locally
// generated 202 for REFER returns ErrInvalidTransaction.
func (tx *Transaction) SendResponse(ctx context.Context, out *SendContext) (TransportSendResult, bool, error) {
	return tx.SendResponseWithOptions(ctx, out, ServerResponseOptions{})
}

// SendResponseWithOptions submits a non-INVITE response with the same
// ownership and reentrancy rules as SendResponse. OnComplete observes the
// native write or failure of an admitted response. A synchronous admission
// error leaves out with the caller and does not invoke OnComplete.
func (tx *Transaction) SendResponseWithOptions(ctx context.Context, out *SendContext, options ServerResponseOptions) (TransportSendResult, bool, error) {
	const action = "send SIP transaction response"
	if tx == nil || tx.record == nil || ctx == nil || !out.live() || !out.ref.Valid() || out.view != nil {
		return TransportSendResult{}, false, endpointError(action, "", ErrInvalidTransaction)
	}
	r := tx.record
	if r.IsInviteServer() {
		return TransportSendResult{}, false, endpointError(action, "", ErrInvalidTransaction)
	}
	// RFC 7647 §5 retires local REFER 202. A bound proxy response still
	// carries the status received from the downstream peer.
	if out.shared.forwardResponseIdentity == nil && obsoleteReferResponse(r.Identity.Key.Method(), out.Message().StatusCode()) {
		return TransportSendResult{}, false, endpointError(action, "", ErrInvalidTransaction)
	}
	if err := r.validateServerResponse(out.Message()); err != nil {
		return TransportSendResult{}, false, endpointError(action, "", err)
	}
	captured, err := r.endpoint.captureDiagnosticTransactionSendContext(ctx)
	if err != nil {
		return TransportSendResult{}, false, endpointError(action, "", err)
	}
	status := out.Message().StatusCode()
	e := r.endpoint
	e.mu.Lock()
	if err := r.checkServerResponseLocked(false); err != nil {
		e.mu.Unlock()
		return TransportSendResult{}, false, endpointError(action, "", err)
	}
	server := &r.server
	early := status == 100 && server.unreliable && time.Now().Before(server.TryingDeadline)
	if early && server.provisional != nil {
		e.mu.Unlock()
		return TransportSendResult{}, false, endpointError(action, "", ErrTransactionState)
	}
	if !early && !r.Lane.Active() && !r.permitsInlineDialogResponseLocked() {
		e.mu.Unlock()
		return TransportSendResult{}, false, endpointError(action, "", ErrTransactionState)
	}
	ownedCtx, cancel := captured.start(e.statelessContext)
	response := serverResponse{ctx: ownedCtx, cancel: cancel, done: ownedCtx.Done(), out: out, validate: options.ValidateResponse, trace: captured.trace}
	if response.canceled() {
		e.mu.Unlock()
		defer response.stop()
		return TransportSendResult{}, false, endpointError(action, "", signaling.Cause(response.ctx))
	}
	if options.OnComplete != nil {
		response.completion = &serverResponseCompletion{callback: options.OnComplete}
	}
	if r.Identity.Method.Kind() == sip.MethodBye {
		r.dialog.acceptInviteBYEResponseLocked(out.Message())
	}
	if early {
		response.out = out.transfer("transaction response")
		response.early = true
		server.provisional = &response
		e.mu.Unlock()
		return TransportSendResult{}, true, nil
	}
	if r.Lane.Active() {
		response.out = out.transfer("transaction response")
		server.queued = true
		r.Lane.Enqueue(transaction.Action{
			Run: func() { r.runQueuedServerResponse(response) }, Discard: response.discard,
		})
		e.mu.Unlock()
		return TransportSendResult{}, true, nil
	}
	hold := r.claimEventLaneLocked()
	server.activate(response)
	e.mu.Unlock()
	defer r.releaseEventLane(hold)
	result, pending, err := r.startServerResponse(response, false)
	return result, pending, endpointError(action, "", err)
}

func obsoleteReferResponse(method string, status int) bool {
	return method == "REFER" && status == 202
}

func (server *nonInviteServerState) activate(response serverResponse) {
	server.active, server.activeCancel, server.activeCompletion = true, response.cancel, response.completion
}

func (r *transactionRecord) validateServerResponse(message *sip.Message) error {
	return r.validateServerResponseFor(message, true)
}

// ValidateResponseDraft checks a prepared response's native transaction
// identity without submitting it or changing ownership. The caller must
// serialize draft edits with this check and later submission.
func (tx *Transaction) ValidateResponseDraft(out *SendContext) error {
	const op = "validate SIP response draft"
	if tx == nil || tx.record == nil || tx.record.Identity.Key.Role() != TransactionServer ||
		!out.live() || out.view != nil || !out.ref.Valid() {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	return endpointError(op, "", tx.record.validateServerResponse(out.Message()))
}

func (r *transactionRecord) validateServerResponseFor(message *sip.Message, checkDraftDialog bool) error {
	callID, err := r.Identity.ServerResponseCallID(message)
	if err != nil {
		return err
	}
	r.endpoint.mu.Lock()
	expected := r.server.callID
	initialNotifier := r.initialServerNotifierLocked()
	r.endpoint.mu.Unlock()
	if callID != expected {
		return ErrInvalidTransaction
	}
	if initialNotifier && r.Identity.Key.Method() == "REFER" && inviteSuccess(message.StatusCode()) && message.StatusCode() != 200 {
		return ErrInvalidTransaction
	}
	if checkDraftDialog && initialNotifier {
		return r.validateDialogInviteResponse(message)
	}
	return nil
}

func (r *transactionRecord) checkServerResponseLocked(composite bool) error {
	if r.endpoint.closing {
		return ErrEndpointClosed
	}
	server := &r.server
	if !r.registration.Valid() || !server.ready || server.compositeReserved != composite ||
		server.active || server.queued || server.finalCommitted ||
		!transaction.CanSendNonInviteResponse(r.Phase.State) {
		return ErrTransactionState
	}
	return server.routeErr
}

func (r *transactionRecord) receiveNonInviteServer(event TransactionEvent) {
	if event.Previous != TransactionNull {
		e := r.endpoint
		e.mu.Lock()
		server := &r.server
		// A reliable writer cannot put an old provisional behind a newer
		// response already in its lane. Remember one duplicate until settlement.
		replay, wait := transaction.ReplayNonInviteDuplicate(event.State, server.replay != nil,
			server.unreliable, server.active || server.queued)
		if wait {
			server.repeatPending = true
		}
		e.mu.Unlock()
		if replay {
			r.replayServerResponse(false)
		} else {
			r.recordDuplicateRequest(wait)
		}
		return
	}
	r.recordTransactionDiagnostic(event)
	armed := true
	if r.server.suppressTrying {
		// Response admission reads the saved route error.
		_ = r.captureServerResponseRoute(event.Receive)
	} else {
		r.captureDialogServerRefresh(event.Receive)
		armed = r.captureServerRoute(event.Receive)
	}
	if r.owner != nil {
		r.owner(r.borrowed, event)
	}
	if !armed {
		r.retireInLane(TransactionProtocolTimer, 0, ErrEndpointCapacity)
	}
}

func (r *transactionRecord) recordDuplicateRequest(wait bool) {
	if wait {
		r.recordTransactionAction("defer_replay", "SIP duplicate request replay deferred", false)
	} else {
		r.recordTransactionAction("suppress", "SIP duplicate request suppressed", false)
	}
}

func (r *transactionRecord) replayServerResponse(timer bool) {
	e := r.endpoint
	e.mu.Lock()
	server := &r.server
	replay := server.replay
	if e.closing || replay == nil {
		e.mu.Unlock()
		return
	}
	if replay.suppress.Load() {
		e.mu.Unlock()
		r.recordTransactionAction("suppress", "SIP response replay suppressed", timer)
		return
	}
	ctx := e.statelessContext
	if !r.IsInviteServer() {
		if server.replayContext == nil {
			server.replayContext, server.cancelReplay = context.WithCancel(e.statelessContext)
		}
		ctx = server.replayContext
	}
	e.mu.Unlock()
	r.recordTransactionAction("replay", "SIP transaction response replayed", timer)
	result := replay.sendResponse(ctx, func(result TransportSendResult) {
		if result.Err != nil {
			r.queueProtocolAction(func() { r.failServerReplay(result.Err) }, nil)
		}
	})
	if result.Err != nil {
		r.failServerReplay(result.Err)
	}
}

func (r *transactionRecord) failServerReplay(err error) {
	if r.Phase.State == TransactionProceeding || r.Phase.State == TransactionCompleted {
		r.reportTransaction(TransactionTransportFailure, r.Phase.State, r.Phase.Status, nil, err)
	}
}

func (r *transactionRecord) resolveServerResponseRoute(in *ReceiveContext) serverResponseRoute {
	e := r.endpoint
	callID, _ := transaction.Singleton(in.message, "Call-ID", "i", sip.HeaderCallID)
	callIDValue, _ := callID.CallID()
	via, _ := transaction.TopVia(in.message)
	route, routeErr := in.ResponseRoute()
	var flow *Transport
	if routeErr == nil && route.ImmediatePeer.IsValid() {
		routeErr = in.WithResponseTransport(func(receiving *Transport, peer netip.AddrPort) error {
			if err := checkImmediateResponseScope(receiving.state, peer, in.meta.udpBinding, nil); err != nil {
				return err
			}
			var err error
			flow, err = e.holdStatelessTransport(&Transport{state: receiving.state, scoped: true, udpBinding: in.meta.udpBinding})
			return err
		})
	} else if routeErr == nil {
		_, via, err := in.responseRouteInput()
		if err != nil {
			routeErr = err
		} else if rport, _ := via.RPort(); !route.Target.Transport.Datagram ||
			route.Target.Port == 0 || (len(via.MAddr()) == 0 && rport != sip.ViaRPortAbsent) {
			routeErr = ErrTransportUnavailable
		}
	}
	return serverResponseRoute{
		route: route, routeErr: routeErr, flow: flow, callID: string(callIDValue),
		viaProtocol: transport.LookupType(string(via.Transport())),
		ready:       true, unreliable: route.Target.Transport.Datagram,
	}
}

func (r *transactionRecord) captureServerResponseRoute(in *ReceiveContext) error {
	route := r.resolveServerResponseRoute(in)
	r.endpoint.mu.Lock()
	r.server.serverResponseRoute = route
	r.endpoint.mu.Unlock()
	return route.routeErr
}

func (r *transactionRecord) captureServerRoute(in *ReceiveContext) bool {
	e := r.endpoint
	route := r.resolveServerResponseRoute(in)
	var automatic *SendContext
	var automaticErr error
	if route.routeErr == nil {
		automatic, automaticErr = e.NewResponse(in, 100, "")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	server := &r.server
	server.serverResponseRoute = route
	server.automatic, server.automaticErr = automatic, automaticErr
	if route.routeErr != nil || e.closing {
		return true
	}
	received := in.ReceivedAt()
	if received.IsZero() {
		received = time.Now()
	}
	server.StartTrying(received, r.timerProfile)
	return r.armProtocolLocked(server.TryingDeadline)
}

func (r *transactionRecord) runQueuedServerResponse(response serverResponse) {
	e := r.endpoint
	e.mu.Lock()
	r.server.queued = false
	err := r.checkServerResponseLocked(false)
	if err == nil {
		r.server.activate(response)
	}
	e.mu.Unlock()
	if err != nil {
		response.completion.remember(time.Time{}, err)
		response.discard()
		return
	}
	// Completion reports the outcome of the accepted response.
	_, _, _ = r.startServerResponse(response, true)
}

type serverLocationResult struct {
	candidates []LocationCandidate
	err        error
}

func (r *transactionRecord) startServerResponse(response serverResponse, accepted bool) (TransportSendResult, bool, error) {
	r.setDiagnosticTrace(response.trace)
	if response.canceled() {
		return r.rejectServerAttempt(response, accepted, signaling.Cause(response.ctx))
	}
	if flow := r.server.flow; flow != nil {
		return r.sendServerResponse(response, accepted, flow, r.server.route.ImmediatePeer)
	}
	if r.server.route.Target.Transport.Type.IsWebSocket() {
		return r.rejectServerAttempt(response, accepted, ErrTransportUnavailable)
	}
	if !accepted {
		response.out = response.out.transfer("transaction response")
	}
	var handoff atomic.Pointer[serverLocationResult]
	deferred := new(serverLocationResult)
	target := r.server.route.Target
	flow := statelessOperation{
		endpoint: r.endpoint, ctx: response.ctx, trace: response.trace, routeDiagnosticsDeferred: true,
		locationDiagnostics: r.deferServerDNSDiagnostics(target),
	}
	flow.locate(target, func(candidates []LocationCandidate, err error) {
		located := &serverLocationResult{candidates: candidates, err: err}
		if handoff.CompareAndSwap(nil, located) {
			return
		}
		r.queueProtocolAction(func() {
			// Route and send failures settle the response through completion.
			_, _, _ = r.sendLocatedServerResponse(response, located)
		}, response.discard)
	})
	if handoff.CompareAndSwap(nil, deferred) {
		return TransportSendResult{}, true, nil
	}
	return r.sendLocatedServerResponse(response, handoff.Load())
}

// deferServerDNSDiagnostics is called by the owner of the response lane.
// Location admission selects the provider or DNS after this snapshot.
func (r *transactionRecord) deferServerDNSDiagnostics(target RouteTarget) *logging.Deferred {
	if _, err := netip.ParseAddr(target.Host); err == nil {
		return nil
	}
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.location.HasDNSLocked() {
		return nil
	}
	owner := r
	for owner.outerEventLane != nil && owner.outerEventLane.Lane.Active() {
		owner = owner.outerEventLane
	}
	if batch := owner.server.dnsDiagnostics; batch != nil {
		return batch
	}
	batch := new(logging.Deferred)
	owner.server.dnsDiagnostics = batch
	after := owner.afterEventLane
	owner.afterEventLane = func() {
		defer batch.Release()
		if after != nil {
			after()
		}
	}
	return batch
}

func (r *transactionRecord) sendLocatedServerResponse(response serverResponse, located *serverLocationResult) (TransportSendResult, bool, error) {
	r.recordLocationDiagnostic(response.trace, len(located.candidates), located.err)
	if located.err != nil {
		return r.rejectServerAttempt(response, true, located.err)
	}
	var failure error
	target := r.server.route.Target
	flow := statelessOperation{endpoint: r.endpoint, ctx: response.ctx, trace: response.trace, routeDiagnosticsDeferred: true}
	for _, candidate := range located.candidates {
		if candidate.Address.Port() != target.Port || candidate.Transport.Info().Protocol != target.Transport.Protocol {
			continue
		}
		transport, release, err := flow.acquire(candidate, target, nil)
		if err == nil {
			r.recordTransportSelection(response.trace, candidate.Transport)
			defer release()
			return r.sendServerResponse(response, true, transport, candidate.Address)
		}
		if failure == nil {
			failure = err
		}
	}
	if failure == nil {
		failure = ErrTransportUnavailable
	}
	return r.rejectServerAttempt(response, true, failure)
}

func (r *transactionRecord) sendServerResponse(response serverResponse, accepted bool, transport *Transport, peer netip.AddrPort) (TransportSendResult, bool, error) {
	status := response.out.Message().StatusCode()
	if err := r.updatePreparedInviteFinalContact(response.out); err != nil {
		return r.rejectServerAttempt(response, accepted, err)
	}
	// An early lower completion may arrive before the send returns its replay.
	// Publish both before queuing the lane action, whose discard can run inline.
	var handoff sync.Mutex
	var submitted bool
	var savedReplay *transactionReplay
	var savedPublished bool
	var completedAt time.Time
	var completedResult TransportSendResult
	queue := func(now time.Time, result TransportSendResult, replay *transactionReplay, published bool) {
		r.queueProtocolAction(func() {
			defer response.stop()
			r.completeTransactionServerResponse(status, now, result, replay, published, response)
		}, func() {
			defer response.stop()
			defer response.completion.finish(result.Err)
			replay.release()
		})
	}
	retainReplay := r.server.unreliable || status == 100
	guards := transactionSendGuards{admitLocked: response.admitLocked}
	invite := r.IsInviteServer()
	var tag string
	var localContact sip.Header
	var admissionRSeq uint32
	var reliableRefresh bool
	var tagHandedOff bool
	r.endpoint.mu.Lock()
	inDialogInvite := invite && r.dialog != nil && r.dialog.initialTx != r
	initialFinal := invite && r.dialog != nil && r.dialog.initialTx == r && inviteSuccess(status)
	initialNotifier := r.initialServerNotifierLocked()
	r.endpoint.mu.Unlock()
	capturedProgress := inDialogInvite && response.capture != nil && inviteReplayProvisional(status)
	refreshSuccess := !initialNotifier && r.isDialogNonInviteRefresh() && inviteSuccess(status)
	if invite {
		retainReplay = status < 200 || status >= 300 || response.capture != nil
		guards.pinReplayUDP = response.capture != nil
		guards.admitLocked = func() error {
			if err := r.checkInviteResponseTagLocked(status, tag); err != nil {
				return err
			}
			finalContactRequired := initialFinal ||
				(inDialogInvite && inviteSuccess(status) && r.Phase.State != TransactionAccepted && r.inviteLocalContactUpdatedLocked())
			if finalContactRequired && !bytes.Equal(localContact.Value(), r.dialog.Info.Contact.Value()) {
				return ErrInvalidDialog
			}
			if inDialogInvite && ((inviteSuccess(status) && r.Phase.State != TransactionAccepted) || reliableRefresh) {
				if err := r.reserveDialogServerRefreshLocked(localContact); err != nil {
					return err
				}
			}
			r.inviteServer.activeFinalAdmitted = inviteSuccess(status)
			r.inviteServer.provisionalAdmissionRSeq = admissionRSeq
			return nil
		}

		defer func() {
			if !tagHandedOff {
				r.endpoint.mu.Lock()
				r.inviteServer.activeFinalAdmitted = false
				r.inviteServer.provisionalAdmissionRSeq = 0
				r.releaseDialogServerRefreshReservationLocked()
				r.rollbackInviteResponseTagLocked()
				r.endpoint.mu.Unlock()
			}
		}()
	}
	if refreshSuccess {
		guards.admitLocked = func() error {
			if response.admitLocked != nil {
				if err := response.admitLocked(); err != nil {
					return err
				}
			}
			return r.reserveDialogServerRefreshLocked(localContact)
		}
		defer func() {
			if !tagHandedOff {
				r.endpoint.mu.Lock()
				r.releaseDialogServerRefreshReservationLocked()
				r.endpoint.mu.Unlock()
			}
		}()
	}
	if (inDialogInvite && inviteSuccess(status)) || capturedProgress || refreshSuccess || initialFinal {
		guards.wire = func(wire []byte) error {
			encoded, err := sip.Parse(wire)
			if err != nil {
				return errors.Join(ErrInvalidTransaction, err)
			}
			if encoded.StatusCode() != status {
				return ErrInvalidTransaction
			}
			if refreshSuccess {
				if err := r.validateServerResponse(encoded); err != nil {
					return err
				}
				key, err := dialogMessageKey(encoded)
				r.endpoint.mu.Lock()
				valid := err == nil && key == r.dialog.Info.Key
				r.endpoint.mu.Unlock()
				if !valid {
					return ErrInvalidDialog
				}
			} else if !initialFinal {
				if err := r.validateDialogInviteResponse(encoded); err != nil {
					return err
				}
			}
			if capturedProgress {
				reliableRefresh = dialog.ReliableRefreshSequence(encoded) != 0
				if !reliableRefresh {
					return nil
				}
			}
			contact, _, err := dialog.RefreshContact(encoded, r.isDialogUpdate())
			if err != nil {
				return errors.Join(ErrInvalidDialogURI, err)
			}
			localContact = contact.Clone()
			return nil
		}
	}
	if initialNotifier {
		guards.wire = func(wire []byte) error {
			return r.validateSubscribeDialogResponseWire(wire, response.out.Message())
		}
	}
	if invite || response.expectedTag != "" {
		guards.message = func(message *sip.Message) error {
			tag = responseToTag(message)
			if response.expectedTag != "" && tag != response.expectedTag {
				return ErrInvalidTransaction
			}
			if invite {
				if err := r.validateDialogInviteResponse(message); err != nil {
					return err
				}
				if response.capture != nil && inviteReplayProvisional(status) {
					_, header, _ := message.FindHeaderByName([]byte("RSeq"), nil, 0)
					seq, _ := strconv.ParseUint(string(bytes.TrimSpace(header.Value())), 10, 32)
					admissionRSeq = uint32(seq)
				}
				return r.stageInviteResponseTag(status, tag)
			}
			return nil
		}
	}
	if response.validate != nil {
		check := guards.message
		guards.message = func(message *sip.Message) error {
			if check != nil {
				if err := check(message); err != nil {
					return err
				}
			}
			return response.validate(message.ReadOnlyView())
		}
	}
	result, pending, saved, err := r.sendPreparedGuarded(response.ctx, response.out, transport, peer, retainReplay, guards, func(result TransportSendResult) {
		now := time.Now()
		response.completion.remember(now, result.Err)
		handoff.Lock()
		if !submitted {
			completedAt, completedResult = now, result
			handoff.Unlock()
			return
		}
		replay := savedReplay
		published := savedPublished
		handoff.Unlock()
		queue(now, result, replay, published)
	})
	if err != nil {
		return r.rejectServerAttempt(response, accepted, err)
	}
	tagHandedOff = true
	defer response.settleAdmission(true)
	now := time.Now()
	if !pending {
		response.completion.remember(now, result.Err)
	}
	if pending {
		var published bool
		defer func() {
			handoff.Lock()
			submitted, savedReplay, savedPublished = true, saved, published
			now, current := completedAt, completedResult
			handoff.Unlock()
			if !now.IsZero() {
				queue(now, current, saved, published)
			}
		}()
		if invite && (status >= 200 || response.capture != nil) {
			var stored *transactionReplay
			var beforeNotify func()
			if response.capture != nil {
				if inviteReplayProvisional(status) {
					stored = saved
				}
				beforeNotify = func() {
					replay := &InviteReplay{wire: saved}
					if stored != nil {
						replay = r.ownInviteProvisionalReplay(stored)
					}
					saved = nil
					response.capture(replay, now, r.timerProfile)
				}
			}
			published = r.publishPendingInviteServerResponse(status, now, stored, beforeNotify)
		}
	} else if response.deferCompletion {
		queue(now, result, saved, false)
	} else {
		defer response.stop()
		r.completeTransactionServerResponse(status, now, result, saved, false, response)
	}
	return result, pending, nil
}

func (r *transactionRecord) rejectServerAttempt(response serverResponse, accepted bool, err error) (TransportSendResult, bool, error) {
	defer response.settleAdmission(false)
	defer response.stop()
	if accepted {
		response.completion.remember(time.Time{}, err)
		status := response.out.Message().StatusCode()
		response.out.Release()
		if response.early && response.canceled() {
			e := r.endpoint
			e.mu.Lock()
			replacement := r.takeAutomaticTryingLocked()
			e.mu.Unlock()
			if replacement.out != nil {
				response.completion.finish(err)
				return r.startServerResponse(replacement, true)
			}
		}
		result := TransportSendResult{Err: err}
		now := time.Now()
		if response.deferCompletion {
			r.queueProtocolAction(func() {
				r.completeTransactionServerResponse(status, now, result, nil, false, response)
			}, func() { response.completion.finish(err) })
		} else {
			r.completeTransactionServerResponse(status, now, result, nil, false, response)
		}
		return result, false, nil
	}
	e := r.endpoint
	e.mu.Lock()
	r.server.active, r.server.activeCancel, r.server.activeCompletion = false, nil, nil
	e.mu.Unlock()
	return TransportSendResult{}, false, err
}

func (r *transactionRecord) completeTransactionServerResponse(status int, now time.Time, result TransportSendResult, replay *transactionReplay, published bool, response serverResponse) {
	r.setDiagnosticTrace(response.trace)
	if r.IsInviteServer() {
		r.completeInviteServerResponseCaptured(status, now, result, replay, published, response.capture, response.written)
	} else {
		r.completeServerResponseWithCompletion(status, now, result, replay, response.completion)
	}
}

func (r *transactionRecord) takeAutomaticTryingLocked() serverResponse {
	e := r.endpoint
	server := &r.server
	if e.closing || !r.registration.Valid() || server.automatic == nil {
		return serverResponse{}
	}
	ctx, cancel := context.WithCancel(e.statelessContext)
	response := serverResponse{ctx: ctx, cancel: cancel, done: ctx.Done(), out: server.automatic}
	server.automatic = nil
	server.activate(response)
	return response
}

func (r *transactionRecord) completeServerResponse(status int, now time.Time, result TransportSendResult, replay *transactionReplay) {
	r.completeServerResponseWithCompletion(status, now, result, replay, nil)
}

func (r *transactionRecord) completeServerResponseWithCompletion(status int, now time.Time, result TransportSendResult, replay *transactionReplay, completion *serverResponseCompletion) {
	e := r.endpoint
	server := &r.server
	e.mu.Lock()
	server.active, server.activeCancel, server.activeCompletion = false, nil, nil
	if e.closing || !r.registration.Valid() {
		cause := ErrTransactionState
		if e.closing {
			cause = ErrEndpointClosed
		}
		r.releaseDialogServerRefreshLocked()
		e.mu.Unlock()
		replay.release()
		completion.finish(cause)
		return
	}
	if result.Err != nil {
		r.releaseDialogServerRefreshReservationLocked()
		state, savedStatus := r.Phase.State, r.Phase.Status
		repeat := server.repeatPending
		server.repeatPending = false
		armed := true
		if state == TransactionTrying && server.automatic != nil {
			armed = r.armProtocolLocked(server.TryingDeadline)
		}
		e.mu.Unlock()
		replay.release()
		completion.finish(result.Err)
		event := TransactionEvent{
			Kind: TransactionTransportFailure, Previous: state, State: state,
			StatusCode: savedStatus, AttemptedStatusCode: status, Err: result.Err,
		}
		r.recordTransactionDiagnostic(event)
		if r.owner != nil {
			r.owner(r.borrowed, event)
		}
		if !armed {
			r.retireInLane(TransactionProtocolTimer, savedStatus, ErrEndpointCapacity)
		} else if repeat {
			r.replayServerResponse(false)
		}
		return
	}
	old, automatic, provisional := server.replay, server.automatic, server.provisional
	server.replay, server.automatic, server.provisional = replay, nil, nil
	server.automaticErr = nil
	repeat := server.repeatPending
	server.repeatPending = false
	next := TransactionProceeding
	if status >= 200 {
		if r.initialServerNotifierLocked() {
			r.commitServerDialogResponseLocked(status)
		} else if r.isDialogNonInviteRefresh() && inviteSuccess(status) {
			r.commitDialogServerRefreshLocked()
		}
		r.releaseDialogServerRefreshLocked()
		next = TransactionCompleted
		server.finalCommitted = true
		server.StartCompleted(now, r.timerProfile, server.unreliable)
	}
	armed := r.armProtocolLocked(server.JDeadline)
	e.mu.Unlock()
	old.release()
	automatic.Release()
	if provisional != nil {
		provisional.discard()
	}
	event := TransactionEvent{Kind: TransactionTransmit, State: next, StatusCode: status, TransmittedAt: now}
	if completion != nil {
		r.reportTransactionEventBeforeOwner(event, func() { completion.finish(nil) })
	} else {
		r.reportTransactionEvent(event)
	}
	if !armed {
		r.retireInLane(TransactionProtocolTimer, status, ErrEndpointCapacity)
	} else if next == TransactionCompleted && !server.unreliable {
		r.retireInLane(TransactionProtocolTimer, status, nil)
	} else if next == TransactionProceeding && repeat {
		r.replayServerResponse(false)
	}
}

func (r *transactionRecord) expireNonInviteServer(now time.Time) {
	e := r.endpoint
	server := &r.server
	e.mu.Lock()
	switch server.OnTimer(r.Phase.State, now, server.active || server.queued) {
	case transaction.ServerTimerRetire:
		r.recordTransactionAction("timer", "SIP transaction retention expired", true)
		status := r.Phase.Status
		e.mu.Unlock()
		r.retireInLane(TransactionProtocolTimer, status, nil)
		return
	case transaction.ServerTimerTrying:
		r.recordTransactionAction("timer", "SIP provisional response timer expired", true)
	default:
		e.mu.Unlock()
		return
	}
	provisional, automaticErr := server.provisional, server.automaticErr
	server.provisional = nil
	var response serverResponse
	if provisional != nil && !provisional.canceled() {
		response = *provisional
		server.activate(response)
	} else {
		response = r.takeAutomaticTryingLocked()
	}
	e.mu.Unlock()
	if provisional != nil && response.out != provisional.out {
		provisional.discard()
	}
	if response.out != nil {
		// Completion reports the outcome of the automatic response.
		_, _, _ = r.startServerResponse(response, true)
	} else if automaticErr != nil {
		r.completeServerResponse(100, now, TransportSendResult{Err: automaticErr}, nil)
	}
}

func (r *transactionRecord) cleanupServerTransport() {
	e := r.endpoint
	e.mu.Lock()
	r.releaseDialogServerRefreshLocked()
	server := &r.server
	flow, automatic, provisional, replay := server.flow, server.automatic, server.provisional, server.replay
	cancel, cancelReplay := server.activeCancel, server.cancelReplay
	completion := server.activeCompletion
	cause := ErrTransactionState
	if e.closing {
		cause = ErrEndpointClosed
	}
	server.flow, server.automatic, server.provisional, server.replay = nil, nil, nil, nil
	server.compositeReserved = false
	server.activeCancel, server.activeCompletion = nil, nil
	server.replayContext, server.cancelReplay = nil, nil
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	completion.finish(cause)
	if cancelReplay != nil {
		cancelReplay()
	}
	flow.Release()
	automatic.Release()
	if provisional != nil {
		provisional.discard()
	}
	replay.release()
}
