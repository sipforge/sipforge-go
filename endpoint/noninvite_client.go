package endpoint

import (
	"bytes"
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/network"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// TransactionClientOptions configures a directly sent non-INVITE request.
type TransactionClientOptions struct {
	// OnResponse runs before the transaction owner sees a matched provisional
	// or final response. The transaction and receive context are borrowed for
	// the call. Use the same calling constraints as a TransactionHandler.
	OnResponse func(*Transaction, *ReceiveContext)
	// MaxRetransmissions limits UDP repeats. Zero permits repeats until F.
	MaxRetransmissions int
	// EnableHiddenRoutes enables the compatibility rule for URI hide.
	EnableHiddenRoutes bool
	// DisableRPort omits rport on the new top Via for UDP.
	DisableRPort bool
}

// The event lane owns client transitions. Endpoint.mu guards deadlines and
// transport references across lifecycle and scheduler decisions.
type nonInviteClientState struct {
	transaction.NonInviteClientDeadlines
	onResponse     func(*Transaction, *ReceiveContext)
	replay         *transactionReplay
	transport      *Transport
	cancelPending  context.CancelFunc
	confirmPending func(time.Time)
	matchResponse  func(*sip.Message) bool
	unreliable     bool
}

// Capture caller methods before admission. Once admitted, the transport
// observes that channel through an endpoint-owned context, so interruption
// can proceed even if application context methods block or reenter Close.
type transactionSendContext struct {
	done        <-chan struct{}
	deadline    time.Time
	hasDeadline bool
	trace       LogTraceContext
}

func captureTransactionSendContext(ctx context.Context) (transactionSendContext, error) {
	done := ctx.Done()
	deadline, hasDeadline := ctx.Deadline()
	if loopContextDone(done) {
		return transactionSendContext{}, network.Cancellation(ctx)
	}
	return transactionSendContext{done: done, deadline: deadline, hasDeadline: hasDeadline}, nil
}

func (e *Endpoint) captureDiagnosticTransactionSendContext(ctx context.Context) (transactionSendContext, error) {
	caller, err := captureTransactionSendContext(ctx)
	if err == nil {
		caller.trace = e.captureTransactionTrace(ctx)
	}
	return caller, err
}

func (s transactionSendContext) start(parent context.Context) (context.Context, context.CancelFunc) {
	child, cancel := context.WithCancelCause(parent)
	if s.done != nil {
		go func() {
			select {
			case <-s.done:
				cause := context.Canceled
				if s.hasDeadline && !time.Now().Before(s.deadline) {
					cause = context.DeadlineExceeded
				}
				cancel(cause)
			case <-child.Done():
			}
		}()
	}
	// Retain the transport's fast check against the captured caller signal.
	// Its cause lookup then uses the owned context after cancellation lands.
	owned := signaling.NewContext(child, context.Background(), s.done, s.deadline, s.hasDeadline)
	return owned, func() { cancel(nil) }
}

// SendRequest submits this client's initial non-INVITE request over the
// selected endpoint transport. A zero peer uses the selected stream's peer.
// Keep out and transport live through submission.
// A submission error leaves out owned by the caller. Acceptance transfers
// one reference. Pending local I/O failures reach the transaction owner.
// Call outside this transaction's callbacks. After initial delivery, the
// endpoint owns the protocol timers independently of ctx.
func (tx *Transaction) SendRequest(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, options TransactionClientOptions) (TransportSendResult, bool, error) {
	const action = "send non-INVITE client request"
	if tx == nil || tx.record == nil || !out.live() || !out.ref.Valid() || out.view != nil ||
		out.isDerivedCancel() || out.isDialogSuccessACK() || out.isRegistrationRequest() || ctx == nil || options.MaxRetransmissions < 0 {
		return TransportSendResult{}, false, endpointError(action, "", ErrInvalidTransaction)
	}
	result, pending, err := tx.record.sendNonInviteClientRequest(ctx, out, transport, peer, options)
	return result, pending, endpointError(action, "", err)
}

func (r *transactionRecord) sendNonInviteClientRequest(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, options TransactionClientOptions) (TransportSendResult, bool, error) {
	if r.Identity.Key.Role() != TransactionClient || r.IsInviteClient() {
		return TransportSendResult{}, false, ErrInvalidTransaction
	}
	message := out.Message()
	if err := r.validateClientTransactionSequence(message); err != nil {
		return TransportSendResult{}, false, err
	}
	caller, err := r.endpoint.captureDiagnosticTransactionSendContext(ctx)
	if err != nil {
		return TransportSendResult{}, false, err
	}
	hold, err := r.claimClientTransactionSend()
	if err != nil {
		return TransportSendResult{}, false, err
	}
	defer r.releaseEventLane(hold)
	r.setDiagnosticTrace(caller.trace)
	openContext := func() (context.Context, context.CancelFunc) {
		return caller.start(r.endpoint.statelessContext)
	}
	return r.sendNonInviteClientInLane(openContext, out, transport, peer, options, nil, nil)
}

func (r *transactionRecord) sendNonInviteClientInLane(openContext func() (context.Context, context.CancelFunc), out *SendContext, transport *Transport, peer netip.AddrPort, options TransactionClientOptions, prepared *statefulRequestRoute, launchFailure *nonInviteLaunchFailure) (TransportSendResult, bool, error) {
	held, peer, err := r.holdClientTransactionTransport(transport, peer)
	if err != nil {
		return TransportSendResult{}, false, err
	}
	handedOff := false
	defer func() {
		if !handedOff {
			held.Release()
		}
	}()
	if err := r.prepareClientTransactionRequest(out, held, options.EnableHiddenRoutes, options.DisableRPort, prepared); err != nil {
		return TransportSendResult{}, false, err
	}
	handedOff = true
	write := nonInviteClientWrite{guards: transactionSendGuards{message: prepared.validate}}
	if prepared != nil {
		write.guards.wire = prepared.checkWire
		if prepared.onWritten != nil {
			write = r.statefulWriteConfirmation(prepared, write)
		}
		if prepared.viaOverride.transport != nil {
			_, generatedVia, _ := out.Message().FindHeaderByName([]byte("Via"), []byte("v"), 0)
			expected := generatedVia.Clone()
			check := write.guards.message
			write.guards.message = func(message *sip.Message) error {
				_, via, ok := message.FindHeaderByName([]byte("Via"), []byte("v"), 0)
				if !ok || !bytes.Equal(via.Value(), expected.Value()) {
					return fmt.Errorf("%w: top Via differs from the selected transport", ErrInvalidTransaction)
				}
				return check(message)
			}
		}
	}
	return r.sendNonInviteClientPrepared(openContext, out, held, peer, options, launchFailure, write)
}

type nonInviteClientWrite struct {
	guards        transactionSendGuards
	settled       func(TransportSendResult)
	onWritten     func(time.Time)
	matchResponse func(*sip.Message) bool
}

func (write nonInviteClientWrite) settle(result TransportSendResult, at time.Time) {
	if write.settled != nil {
		write.settled(result)
	}
	if write.onWritten != nil && result.Err == nil {
		if at.IsZero() {
			at = time.Now()
		}
		write.onWritten(at)
	}
}

func (r *transactionRecord) statefulWriteConfirmation(prepared *statefulRequestRoute, write nonInviteClientWrite) nonInviteClientWrite {
	var sentFrom, sentTo string
	wantCallID, wantSequence, wantMethod := prepared.callID, r.Identity.CSeq, r.Identity.Method
	write.onWritten = prepared.onWritten
	write.guards.message = func(message *sip.Message) error {
		if err := prepared.validate(message); err != nil {
			return err
		}
		var err error
		sentFrom, sentTo, err = statefulPartyTags(message)
		return err
	}
	write.matchResponse = func(message *sip.Message) bool {
		sequence, method, err := transaction.CSeq(message, false)
		if err != nil || sequence != wantSequence || !method.Equal(wantMethod) {
			return false
		}
		callID, err := transaction.CallID(message)
		if err != nil || callID != wantCallID {
			return false
		}
		from, to, err := statefulPartyTags(message)
		return err == nil && from == sentFrom && (sentTo == "" || to == sentTo)
	}
	return write
}

func statefulPartyTags(message *sip.Message) (fromTag, toTag string, err error) {
	from, err := transaction.Singleton(message, "From", "f", sip.HeaderFrom)
	if err != nil {
		return "", "", err
	}
	to, err := transaction.Singleton(message, "To", "t", sip.HeaderTo)
	if err != nil {
		return "", "", err
	}
	fromAddress, _ := from.Address()
	toAddress, _ := to.Address()
	fromBytes, _ := fromAddress.Tag()
	toBytes, _ := toAddress.Tag()
	return string(fromBytes), string(toBytes), nil
}

// sendNonInviteClientPrepared owns the given transport hold, including on
// rejection. The state machine keeps it on reliable transport acceptance.
func (r *transactionRecord) sendNonInviteClientPrepared(openContext func() (context.Context, context.CancelFunc), out *SendContext, held *Transport, peer netip.AddrPort, options TransactionClientOptions, launchFailure *nonInviteLaunchFailure, write nonInviteClientWrite) (TransportSendResult, bool, error) {
	var keepTransport bool
	defer func() {
		if !keepTransport {
			held.Release()
		}
	}()
	info := held.Info()
	owned, stop := openContext()
	var acceptedPending bool
	defer func() {
		if !acceptedPending {
			stop()
		}
	}()
	result, pending, replay, err := r.sendPreparedGuarded(owned, out, held, peer, info.Datagram, write.guards, func(result TransportSendResult) {
		var at time.Time
		if write.onWritten != nil && result.Err == nil {
			at = time.Now()
		}
		stop()
		write.settle(result, at)
		r.nonInviteClientWriteDone(result)
	})
	if err != nil {
		return result, pending, err
	}
	acceptedPending = pending
	var cancelPending context.CancelFunc
	var confirmPending func(time.Time)
	if pending {
		cancelPending = stop
		if write.settled != nil || write.onWritten != nil {
			// A response proves a specialized write reached the peer even if
			// its local stream completion is still pending.
			confirmPending = func(at time.Time) { write.settle(TransportSendResult{}, at) }
		}
	} else {
		write.settle(result, time.Time{})
	}
	keepTransport = !info.Datagram
	r.beginNonInviteClient(held, info.Datagram, replay, options, cancelPending, confirmPending, write.matchResponse, result.Err, launchFailure)
	return result, pending, nil
}

func (r *transactionRecord) holdClientTransactionTransport(transport *Transport, peer netip.AddrPort) (*Transport, netip.AddrPort, error) {
	if transport == nil || transport.state == nil || transport.state.endpoint != r.endpoint {
		return nil, netip.AddrPort{}, ErrUnsuitableTransport
	}
	peer, err := clientTransactionPeer(transport, peer)
	if err != nil {
		return nil, netip.AddrPort{}, err
	}
	if transport.state.info.Datagram {
		// Pin the current registration before preparing Via's published
		// address. A restart can change both while preparing the request.
		scope, err := r.transactionUDPScope(transport)
		if err != nil {
			return nil, netip.AddrPort{}, err
		}
		held, err := r.endpoint.holdStatelessTransport(scope)
		if err != nil {
			return nil, netip.AddrPort{}, err
		}
		held.udpRegistration = scope.udpRegistration
		return held, peer, nil
	}
	held, err := r.endpoint.holdStatelessTransport(transport)
	return held, peer, err
}

func clientTransactionPeer(transport *Transport, peer netip.AddrPort) (netip.AddrPort, error) {
	state := transport.state
	info := state.info
	if !responseNetworkTransport(info.Type) {
		return netip.AddrPort{}, ErrUnsuitableTransport
	}
	if info.Reliable {
		stream := state.stream
		if stream == nil || (info.Secure && !info.Type.IsWebSocket() && stream.Direction() != StreamOutbound) {
			return netip.AddrPort{}, ErrUnsuitableTransport
		}
		if peer != (netip.AddrPort{}) && (peer.Port() != stream.Peer().Port() || peer.Addr().Unmap() != stream.Peer().Addr().Unmap()) {
			return netip.AddrPort{}, ErrUnsuitableTransport
		}
		peer = stream.Peer()
	}
	addr := peer.Addr().Unmap()
	if peer.Port() == 0 || !routing.IsConcreteAddress(addr) || addr.IsMulticast() || !info.Family.Matches(addr) {
		return netip.AddrPort{}, ErrUnsuitableTransport
	}
	return peer, nil
}

func (r *transactionRecord) claimClientTransactionSend() (lifetime.Ref, error) {
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return lifetime.Ref{}, ErrEndpointClosed
	}
	if r.statefulOwned || r.Lane.Active() || r.Phase.State != TransactionNull || !r.registration.Valid() {
		return lifetime.Ref{}, ErrTransactionState
	}
	return r.claimEventLaneLocked(), nil
}

func (r *transactionRecord) validateClientTransactionSequence(m *sip.Message) error {
	if m == nil || !m.IsRequest() {
		return fmt.Errorf("%w: client submission requires a SIP request", ErrInvalidTransaction)
	}
	cseq, method, err := transaction.CSeq(m, r.IsInviteClient())
	if err != nil {
		return err
	}
	if cseq != r.Identity.CSeq || string(method.Token()) != r.Identity.Key.Method() {
		return fmt.Errorf("%w: request CSeq differs from the client transaction", ErrInvalidTransaction)
	}
	return nil
}

func (r *transactionRecord) startNonInviteClient(transport *Transport, unreliable bool, replay *transactionReplay, options TransactionClientOptions, cancelPending context.CancelFunc, sendErr error) {
	r.beginNonInviteClient(transport, unreliable, replay, options, cancelPending, nil, nil, sendErr, nil)
}

type nonInviteLaunchFailure struct {
	kind TransactionEventKind
	err  error
}

// An alternate's caller can retain the event lane and settle a synchronous
// post-admission failure after evaluating the remaining candidate list.
func (r *transactionRecord) beginNonInviteClient(transport *Transport, unreliable bool, replay *transactionReplay, options TransactionClientOptions, cancelPending context.CancelFunc, confirmPending func(time.Time), matchResponse func(*sip.Message) bool, sendErr error, launchFailure *nonInviteLaunchFailure) {
	now := time.Now()
	client := nonInviteClientState{
		onResponse: options.OnResponse, replay: replay, unreliable: unreliable,
		cancelPending: cancelPending, confirmPending: confirmPending, matchResponse: matchResponse,
	}
	client.Start(now, r.timerProfile, unreliable, options.MaxRetransmissions)
	if !unreliable {
		client.transport = transport
	}
	e := r.endpoint
	e.mu.Lock()
	r.client = client
	armed := sendErr != nil || r.armProtocolLocked(client.ActiveDeadline())
	e.mu.Unlock()
	var failure nonInviteLaunchFailure
	switch {
	case sendErr != nil:
		failure = nonInviteLaunchFailure{kind: TransactionTransportFailure, err: sendErr}
	case !armed:
		failure = nonInviteLaunchFailure{kind: TransactionProtocolTimer, err: ErrEndpointCapacity}
	}
	if failure.err != nil {
		if launchFailure != nil {
			*launchFailure = failure
		} else {
			defer r.retireInLane(failure.kind, 0, failure.err)
		}
	}
	r.reportTransaction(TransactionTransmit, TransactionCalling, 0, nil, nil)
}

func (r *transactionRecord) nonInviteClientWriteDone(result TransportSendResult) {
	if result.Err != nil {
		r.queueProtocolAction(func() { r.failNonInviteClient(result.Err) }, nil)
	}
}

func (r *transactionRecord) failNonInviteClient(err error) {
	if r.Phase.AwaitingClientResponse() {
		r.retireInLane(TransactionTransportFailure, 0, err)
	}
}

func (r *transactionRecord) receiveNonInviteClient(event TransactionEvent) {
	switch {
	case r.Phase.State == TransactionNull:
		if !r.statefulOwned && r.owner != nil {
			r.owner(r.borrowed, event)
		}
	case r.Phase.AwaitingClientResponse():
		if match := r.client.matchResponse; match != nil && !match(event.Receive.message) {
			return
		}
		if d := r.dialog; d != nil {
			in := event.Receive
			if err := r.matchOrdinaryDialogResponse(in, d); err != nil {
				event.Err = err
				if r.owner != nil {
					r.owner(r.borrowed, event)
				}
				return
			}
			previous := in.dialog
			in.dialog = d
			defer func() { in.dialog = previous }()
		}
		if confirm := r.client.confirmPending; confirm != nil {
			e := r.endpoint
			e.mu.Lock()
			// The admitted writer owns context cleanup after the response
			// proves delivery. Transaction retirement must let it settle.
			r.client.confirmPending, r.client.cancelPending = nil, nil
			e.mu.Unlock()
			confirm(event.Receive.ReceivedAt())
		}
		if event.StatusCode < 200 {
			if callback := r.client.onResponse; callback != nil {
				callback(r.borrowed, event.Receive)
			}
			r.reportTransaction(TransactionReceive, TransactionProceeding, event.StatusCode, event.Receive, nil)
			return
		}
		r.completeNonInviteClient(event)
	case r.Phase.State == TransactionCompleted:
		r.recordTransactionAction("suppress", "SIP response ignored during retention", false)
	}
}

func (r *transactionRecord) completeNonInviteClient(event TransactionEvent) {
	var target *sip.URI
	if r.isDialogNonInviteRefresh() && inviteSuccess(event.StatusCode) {
		target, _ = dialog.RefreshTarget(event.Receive.message)
	}
	e := r.endpoint
	e.mu.Lock()
	client := &r.client
	if r.isDialogNonInviteRefresh() {
		local := r.releaseDialogClientRefreshLocked()
		if inviteSuccess(event.StatusCode) {
			_ = r.commitDialogRefreshLocked(r.dialog, target, local)
		}
	}
	replay, transport, callback := client.replay, client.transport, client.onResponse
	cancelPending := client.cancelPending
	unreliable := client.unreliable
	client.replay, client.transport, client.onResponse, client.cancelPending = nil, nil, nil, nil
	client.matchResponse = nil
	client.RetransmitAt, client.TimeoutAt = time.Time{}, time.Time{}
	r.armProtocolLocked(time.Time{})
	e.mu.Unlock()
	if cancelPending != nil {
		cancelPending()
	}
	if transport != nil {
		defer transport.Release()
	}
	defer r.finishNonInviteClient(event, unreliable)
	if replay != nil {
		replay.release()
	}
	if callback != nil {
		callback(r.borrowed, event.Receive)
	}
}

func (r *transactionRecord) finishNonInviteClient(event TransactionEvent, unreliable bool) {
	if unreliable {
		e := r.endpoint
		e.mu.Lock()
		r.client.CompleteAt = time.Now().Add(r.timerProfile.T4)
		armed := r.armProtocolLocked(r.client.CompleteAt)
		e.mu.Unlock()
		if !armed {
			defer r.retireInLane(TransactionProtocolTimer, event.StatusCode, ErrEndpointCapacity)
		}
	} else {
		defer r.retireInLane(TransactionProtocolTimer, event.StatusCode, nil)
	}
	r.reportTransaction(TransactionReceive, TransactionCompleted, event.StatusCode, event.Receive, nil)
}

func (r *transactionRecord) expireNonInviteClient(now time.Time) {
	switch r.client.OnTimer(r.Phase.State, now) {
	case transaction.ClientTimerRetire:
		r.recordTransactionAction("timer", "SIP transaction retention expired", true)
		r.retireInLane(TransactionProtocolTimer, r.Phase.Status, nil)
	case transaction.ClientTimerTimeout:
		r.retireInLane(TransactionProtocolTimer, 408, ErrTransactionTimeout)
	case transaction.ClientTimerRetransmit:
		r.retransmitNonInviteClient(now)
	}
}

func (r *transactionRecord) retransmitNonInviteClient(now time.Time) {
	c := &r.client
	r.recordTransactionAction("retransmit", "SIP transaction request retransmitted", true)
	result := c.replay.send()
	if result.Err != nil {
		r.failNonInviteClient(result.Err)
		return
	}
	e := r.endpoint
	e.mu.Lock()
	c.MarkRetransmitted(r.Phase.State, now, r.timerProfile.T2)
	armed := r.armProtocolLocked(c.ActiveDeadline())
	e.mu.Unlock()
	if !armed {
		r.retireInLane(TransactionProtocolTimer, 0, ErrEndpointCapacity)
	}
}

func (r *transactionRecord) cleanupNonInviteClient() {
	e := r.endpoint
	e.mu.Lock()
	client := r.client
	r.releaseDialogClientRefreshLocked()
	r.client = nonInviteClientState{}
	e.mu.Unlock()
	if client.cancelPending != nil {
		client.cancelPending()
	}
	if client.replay != nil {
		client.replay.release()
	}
	if client.transport != nil {
		client.transport.Release()
	}
}
