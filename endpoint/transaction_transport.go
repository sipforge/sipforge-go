package endpoint

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// A replay belongs to the event lane once committed. A pending action can
// instead discard it during retirement.
type transactionReplay struct {
	transport *Transport
	peer      netip.AddrPort
	wire      []byte
	once      sync.Once
	refs      atomic.Int32
	suppress  atomic.Bool // Acknowledged provisional or retired session replay.
}

func (r *transactionRecord) sendPrepared(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, saveReplay bool, done func(TransportSendResult)) (TransportSendResult, bool, *transactionReplay, error) {
	return r.sendPreparedChecked(ctx, out, transport, peer, saveReplay, nil, done)
}

func (r *transactionRecord) sendPreparedChecked(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, saveReplay bool, check func(*sip.Message) error, done func(TransportSendResult)) (TransportSendResult, bool, *transactionReplay, error) {
	return r.sendPreparedGuarded(ctx, out, transport, peer, saveReplay, transactionSendGuards{message: check}, done)
}

type transactionSendGuards struct {
	message      func(*sip.Message) error
	wire         func([]byte) error
	admitLocked  func() error
	pinReplayUDP bool
}

func (r *transactionRecord) sendPreparedGuarded(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, saveReplay bool, guards transactionSendGuards, done func(TransportSendResult)) (TransportSendResult, bool, *transactionReplay, error) {
	if transport == nil || transport.state == nil || transport.state.endpoint != r.endpoint {
		return TransportSendResult{}, false, nil, ErrUnsuitableTransport
	}
	if err := transport.validateWebSocketResponse(out); err != nil {
		return TransportSendResult{}, false, nil, err
	}
	guards, err := r.forwardingSendGuards(out, guards)
	if err != nil {
		return TransportSendResult{}, false, nil, err
	}
	status := out.Message().StatusCode()
	options := transportEncodeOptions{
		validate: func(message *sip.Message) error {
			if err := r.validateTransactionSend(message, status); err != nil {
				return err
			}
			if guards.message != nil {
				return guards.message(message)
			}
			return nil
		},
		admitLocked: guards.admitLocked,
	}
	if transport.state.info.Datagram {
		scope, err := r.transactionUDPScope(transport)
		if err != nil {
			return TransportSendResult{}, false, nil, err
		}
		transport = scope
		if r.Identity.Key.Role() == TransactionClient {
			options.maxWire = statelessRequestUDPLimit
		}
	} else if transport.state.stream == nil {
		return TransportSendResult{}, false, nil, ErrUnsuitableTransport
	}
	var replay *transactionReplay
	if saveReplay || guards.wire != nil {
		options.capture = func(wire []byte) error {
			if guards.wire != nil {
				if err := guards.wire(wire); err != nil {
					return err
				}
			}
			if !saveReplay {
				return nil
			}
			var err error
			replay, err = r.endpoint.captureReplay(transport, peer, wire, guards.pinReplayUDP)
			return err
		}
	}
	accepted := false
	defer func() {
		if !accepted {
			replay.release()
		}
	}()
	var result TransportSendResult
	var pending bool
	if transport.state.info.Datagram {
		result, err = transport.sendEncodedUDP(ctx, out, peer, options)
	} else {
		result, pending, err = transport.sendEncodedStream(ctx, out, peer, nil, done, options)
	}
	if err != nil {
		return result, pending, nil, err
	}
	accepted = true
	return result, pending, replay, nil
}

func (r *transactionRecord) validateTransactionSend(message *sip.Message, status int) error {
	if status != message.StatusCode() {
		return ErrInvalidTransaction
	}
	if r.Identity.Key.Role() == TransactionServer {
		return r.validateServerResponse(message)
	}
	if err := r.validateClientTransactionSequence(message); err != nil {
		return err
	}
	via, err := transaction.TopVia(message)
	if err != nil {
		return err
	}
	branch, _ := via.Branch()
	if string(branch) != r.Identity.Branch {
		return ErrInvalidTransaction
	}
	return nil
}

func (r *transactionRecord) prepareClientTransactionRequest(out *SendContext, held *Transport, enableHiddenRoutes, disableRPort bool, prepared *statefulRequestRoute) error {
	var err error
	if prepared == nil {
		_, err = out.prepareRequestRoute(RequestRouteOptions{Transport: held, EnableHiddenRoutes: enableHiddenRoutes}, true)
	} else {
		_, err = selectRequestTransport(prepared.target, held, prepared.target.Transport.Type, false)
	}
	if err != nil {
		return err
	}
	message := out.Message()
	if err := message.EnableSIPSRouteWire(); err != nil {
		return err
	}
	published := r.dialogVia
	r.dialogVia = PublishedAddress{}
	if prepared != nil && prepared.via != nil {
		published, err = prepared.via(held)
		if err != nil {
			return err
		}
	}
	if published == (PublishedAddress{}) && prepared != nil {
		published = prepared.viaOverride.forTransport(held)
	}
	if published == (PublishedAddress{}) {
		published = held.PublishedAddr()
	}
	return writeRequestViaWithBranch(message, held.Info(), published, disableRPort, []byte(r.Identity.Branch))
}

func (r *transactionRecord) transactionUDPScope(transport *Transport) (*Transport, error) {
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := transport.checkTransportLocked(); err != nil {
		return nil, err
	}
	state := transport.state
	if !state.matchesUDPBindingLocked(transport.udpBinding) || state.datagram.Registration() == nil ||
		(transport.udpRegistration != nil && transport.udpRegistration != state.datagram.Registration()) {
		return nil, ErrTransportUnavailable
	}
	return &Transport{state: state, scoped: true, udpBinding: state.datagram.Generation(), udpRegistration: state.datagram.Registration()}, nil
}

func (r *transactionRecord) captureTransactionReplay(scope *Transport, peer netip.AddrPort, wire []byte) (*transactionReplay, error) {
	return r.endpoint.captureReplay(scope, peer, wire, false)
}

func (e *Endpoint) captureReplay(scope *Transport, peer netip.AddrPort, wire []byte, pinUDP bool) (*transactionReplay, error) {
	e.mu.Lock()
	if len(wire) > e.limits.TransactionReplayBytes-e.transactionReplayBytes {
		e.mu.Unlock()
		return nil, ErrEndpointCapacity
	}
	transport, err := e.holdStatelessTransportLocked(scope)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}
	if pinUDP {
		transport.udpRegistration = scope.udpRegistration
	}
	e.transactionReplayBytes += len(wire)
	e.mu.Unlock()
	replay := &transactionReplay{transport: transport, peer: peer, wire: bytes.Clone(wire)}
	replay.refs.Store(1)
	return replay, nil
}

func (replay *transactionReplay) release() {
	if replay == nil {
		return
	}
	replay.once.Do(replay.releaseUse)
}

func (replay *transactionReplay) releaseUse() {
	if replay.refs.Add(-1) != 0 {
		return
	}
	e := replay.transport.state.endpoint
	e.mu.Lock()
	e.transactionReplayBytes -= len(replay.wire)
	e.mu.Unlock()
	replay.wire = nil
	replay.transport.Release()
}

func (replay *transactionReplay) send() TransportSendResult {
	if replay == nil {
		return TransportSendResult{Err: ErrTransportUnavailable}
	}
	transport := replay.transport
	result, err := transport.writeStatelessRawUDP(transport.state.endpoint.statelessContext, replay.wire, replay.peer)
	if err != nil {
		result.Err = errors.Join(result.Err, err)
	}
	return result
}

// sendResponse issues a frozen response. The transaction lane owns the
// current replay. An accepted pending write retains its separate use until
// settlement even if the lane replaces the current response.
func (replay *transactionReplay) sendResponse(ctx context.Context, done func(TransportSendResult)) TransportSendResult {
	if replay.transport.state.info.Datagram {
		return replay.send()
	}
	replay.refs.Add(1)
	send := &streamSend{caller: ctx, wire: replay.wire, afterRelease: func(result TransportSendResult) {
		replay.releaseUse()
		done(result)
	}}
	result, pending, err := replay.transport.startStreamSend(send, nil, replay.peer)
	if !pending {
		replay.releaseUse()
	}
	if err != nil {
		result.Err = errors.Join(result.Err, err)
	}
	return result
}

// InviteReplay owns a frozen INVITE response or success ACK and its original
// transport and peer. Methods may be called concurrently. The owner must
// call Release when the replay is no longer needed. Do not copy the handle.
type InviteReplay struct {
	mu          sync.Mutex
	wire        *transactionReplay
	timer       scheduler.Entry
	pending     bool
	provisional *transactionRecord
}

func (tx *transactionRecord) ownInviteProvisionalReplay(wire *transactionReplay) *InviteReplay {
	wire.refs.Add(1) // The INVITE transaction still owns the original use.
	return &InviteReplay{wire: wire, provisional: tx}
}

// Repeat submits the frozen message directly on its original transport and
// peer. It returns an admission or inline write error. Reliable writes can be
// accepted pending and retain the wire until settlement. The call does not run
// message hooks or affect transaction state.
func (r *InviteReplay) Repeat(ctx context.Context) error {
	const op = "repeat SIP INVITE message"
	if r == nil || ctx == nil {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	r.mu.Lock()
	wire := r.wire
	if wire == nil || wire.suppress.Load() {
		r.mu.Unlock()
		return endpointError(op, "", ErrTransactionState)
	}
	wire.refs.Add(1)
	r.mu.Unlock()
	defer wire.releaseUse()

	if wire.transport.Info().Datagram {
		result, err := wire.transport.writeStatelessRawUDP(ctx, wire.wire, wire.peer)
		return endpointError(op, "", errors.Join(result.Err, err))
	}
	result := wire.sendResponse(ctx, func(TransportSendResult) {})
	return endpointError(op, "", result.Err)
}

// After schedules one callback on the endpoint's bounded timer scheduler.
// A zero delay is allowed. Only one callback per replay may be pending, and
// the callback can rearm After. Callbacks run outside the replay lock and must
// return for endpoint shutdown to finish.
func (r *InviteReplay) After(delay time.Duration, run func()) error {
	const op = "schedule SIP INVITE replay"
	if r == nil || run == nil || delay < 0 {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wire == nil || r.wire.suppress.Load() || r.pending {
		return endpointError(op, "", ErrTransactionState)
	}
	e := r.wire.transport.state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return endpointError(op, "", ErrEndpointClosed)
	}
	if !e.timers.Schedule(&r.timer, delay, nil, func(*scheduler.Scheduler, *scheduler.Entry) {
		r.mu.Lock()
		if r.wire == nil {
			r.mu.Unlock()
			return
		}
		r.pending = false
		r.mu.Unlock()
		run()
	}) {
		return endpointError(op, "", ErrEndpointCapacity)
	}
	r.pending = true
	return nil
}

// Release prevents new submissions, cancels an unclaimed callback and drops
// the replay ownership. In-flight submissions retain their own storage until
// settlement. A callback already claimed may finish after Release. Releasing
// a captured provisional also stops duplicate-INVITE replay of that snapshot.
// Releasing a nil or already released handle has no effect.
func (r *InviteReplay) Release() {
	if r == nil {
		return
	}
	r.mu.Lock()
	wire := r.wire
	if wire != nil && r.provisional != nil {
		wire.suppress.Store(true)
	}
	r.wire, r.pending = nil, false
	r.mu.Unlock()
	if wire != nil {
		wire.transport.state.endpoint.timers.Cancel(&r.timer)
		if r.provisional == nil {
			wire.release()
		} else {
			r.provisional.detachInviteProvisionalReplay(wire)
			wire.releaseUse()
		}
	}
}

func (tx *transactionRecord) detachInviteProvisionalReplay(wire *transactionReplay) {
	tx.queueProtocolAction(func() {
		tx.endpoint.mu.Lock()
		if tx.server.replay != wire {
			tx.endpoint.mu.Unlock()
			return
		}
		tx.server.replay, tx.server.repeatPending = nil, false
		tx.endpoint.mu.Unlock()
		wire.release()
	}, nil)
}
