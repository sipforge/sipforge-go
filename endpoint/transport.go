package endpoint

import (
	"errors"
	"net/netip"
	"time"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/transport"
)

// ErrTransportClosed indicates that the handle no longer permits transport work.
var ErrTransportClosed = transport.ErrClosed

// Transport identifies an endpoint-owned transport. Do not copy it by value.
// Startup and message contexts provide borrowed handles. Retain acquires an
// independent handle. Serialize Release with other operations on that handle.
type Transport struct {
	state           *transportState
	ref             lifetime.Ref
	scoped          bool
	udpBinding      uint64
	udpRegistration *socket.Registration
}

type transportState struct {
	endpoint   *Endpoint
	order      uint64
	borrowed   *Transport
	info       TransportInfo
	resource   lifetime.Resource
	udpOptions UDPOptions
	stream     *streamState

	// The endpoint mutex protects the live binding and metadata.
	datagram  transport.UDPBinding
	local     netip.AddrPort
	published PublishedAddress

	registration  lifetime.Ref
	externalHolds int
	receive       func(*ReceiveContext)
	options       loopOptions
	handler       func(*Transport, TransportStateEvent)
	retired       bool
}

// TransportStateEvent identifies a lifecycle transition on a transport.
type TransportStateEvent = transport.StateEvent

const (
	TransportStateShutdown     = transport.StateShutdown
	TransportStateDestroyed    = transport.StateDestroyed
	TransportStateConnected    = transport.StateConnected
	TransportStateDisconnected = transport.StateDisconnected
)

type loopOptions struct {
	receiveDelay, completionDelay time.Duration
	discard, failure              bool
}

// StartLoopTransport registers a datagram loop and returns an endpoint-owned
// borrow. Use Retain before graceful withdrawal to keep using the transport.
// The optional receive function borrows its context through that call.
// Independent deliveries can invoke receive concurrently. Do not call
// Endpoint.Close from the receive function.
func (e *Endpoint) StartLoopTransport(receive func(*ReceiveContext)) (*Transport, error) {
	const op = "start loop transport"
	if e == nil || e.done == nil {
		return nil, endpointError(op, "", ErrEndpointClosed)
	}
	e.mu.Lock()
	if err := e.checkTransportCapacityLocked(); err != nil {
		e.mu.Unlock()
		e.logUntracedDiagnosticError(LogWarn, "transport", "start", "transport registration refused", err)
		return nil, endpointError(op, "", err)
	}
	state := &transportState{endpoint: e, info: TransportLoopDatagram.Info(), receive: receive}
	transport := e.publishTransportLocked(state)
	e.mu.Unlock()
	e.logTransportLifecycle(LogInfo, state.info.Type, "start", "transport started")
	return transport, nil
}

func (e *Endpoint) checkTransportCapacityLocked() error {
	if e.closing {
		return ErrEndpointClosed
	}
	if e.transports.Len()+e.webSocket.establishing >= e.limits.TransportRegistrations {
		return ErrEndpointCapacity
	}
	return nil
}

func (e *Endpoint) publishTransportLocked(state *transportState) *Transport {
	state.order = e.transports.Register(state, state.stream != nil)
	if e.references != nil {
		state.resource.Init(e.references, "transport", state.order)
	}
	state.resource.AddCleanup(state.finish)
	state.registration, _ = state.resource.Retain("endpoint")
	state.borrowed = &Transport{state: state}
	return state.borrowed
}

// AcquireUDP returns an owned handle to the earliest registered active UDP
// transport of kind TransportUDP or TransportUDP6. The handle is tied to
// the current socket registration. Release it when finished, and acquire
// another handle after the transport restarts.
func (e *Endpoint) AcquireUDP(kind TransportType) (*Transport, error) {
	const op = "acquire UDP transport"
	if e == nil || e.done == nil {
		return nil, endpointError(op, "", ErrEndpointClosed)
	}
	if kind != TransportUDP && kind != TransportUDP6 {
		return nil, endpointError(op, "", ErrUnsuitableTransport)
	}
	held, _, err := e.acquireStatelessUDP(kind)
	return held, endpointError(op, "", err)
}

func (e *Endpoint) acquireStatelessUDP(kind TransportType) (*Transport, func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, nil, ErrEndpointClosed
	}
	selected, ok := e.transports.Earliest(func(state *transportState) bool {
		return state.info.Type == kind && state.registration.Valid() && state.datagram.Active()
	})
	if !ok {
		return nil, nil, ErrTransportUnavailable
	}
	held := selected.retainTransportLocked()
	if held == nil {
		return nil, nil, ErrTransportUnavailable
	}
	held.udpRegistration = selected.datagram.Registration()
	return held, held.Release, nil
}

// Info returns a value snapshot of the transport's metadata. A retained
// handle keeps metadata accessible through endpoint retirement until Release.
// The state callback can inspect metadata during destruction.
func (t *Transport) Info() TransportInfo {
	if t == nil || t.state == nil {
		return TransportInfo{}
	}
	return t.state.info
}

// SetStateHandler replaces the handler for future Shutdown and Destroyed
// events and, for streams, Connected and Disconnected events. A nil handler
// clears it. The event argument identifies the transition. A StreamInfo
// snapshot can already reflect a later transition. Events borrow the canonical
// transport and execute outside endpoint locks. Do not call or wait for
// Endpoint.Close from the handler. A stream handler must return before it
// waits for this stream's send completions. State handlers for independent
// transports may overlap. The final Release can deliver Destroyed after
// Endpoint.Close returns, so keep handler state valid through that release.
func (t *Transport) SetStateHandler(handler func(*Transport, TransportStateEvent)) error {
	if t == nil || t.state == nil {
		return ErrTransportClosed
	}
	e := t.state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := t.checkTransportLocked(); err != nil {
		return err
	}
	t.state.handler = handler
	return nil
}

// Retain acquires an independently releasable handle while the endpoint still
// has the transport registered. It returns nil if acquisition is unavailable.
func (t *Transport) Retain() *Transport {
	if t == nil || t.state == nil {
		return nil
	}
	state := t.state
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing || !state.registration.Valid() {
		return nil
	}
	return state.retainTransportLocked()
}

func (state *transportState) retainTransportLocked() *Transport {
	ref, ok := state.resource.Retain("caller")
	if !ok {
		return nil
	}
	state.externalHolds++
	state.streamIdleChangedLocked()
	return &Transport{state: state, ref: ref}
}

// Shutdown withdraws the transport from registration. Retained handles and
// accepted operations remain usable while the endpoint is live. Repeated
// withdrawal through the same transport is harmless.
func (t *Transport) Shutdown() error {
	if t == nil || t.state == nil {
		return ErrTransportClosed
	}
	state := t.state
	if state.stream != nil {
		state.shutdownStream()
		return nil
	}
	e := state.endpoint
	e.mu.Lock()
	withdrawal := state.withdrawLocked()
	e.mu.Unlock()
	withdrawal.notify()
	return nil
}

// Release drops a retained handle. A borrowed handle has no release obligation.
// A retained handle may be released after endpoint shutdown. Reference
// diagnostics detect repeated release of an acquired handle.
func (t *Transport) Release() {
	if t == nil || !t.ref.Valid() {
		return
	}
	// Claim the tracked release before touching mutable handle state. A
	// concurrent duplicate reaches the ownership trap without reading state.
	t.ref.Release()
	t.state.dropExternalHold()
	t.state = nil
	if !t.ref.IsTracked() {
		t.ref = lifetime.Ref{}
	}
}

func (state *transportState) dropExternalHold() {
	e := state.endpoint
	e.mu.Lock()
	state.externalHolds--
	if state.stream != nil && state.externalHolds == 0 {
		state.stream.Activity(time.Now())
		state.streamIdleChangedLocked()
	}
	e.mu.Unlock()
}

type transportWithdrawal struct {
	state   *transportState
	ref     lifetime.Ref
	handler func(*Transport, TransportStateEvent)
	claimed bool
}

func (state *transportState) withdrawLocked() transportWithdrawal {
	if !state.registration.Valid() {
		return transportWithdrawal{}
	}
	withdrawal := transportWithdrawal{
		state:   state,
		ref:     state.registration,
		handler: state.handler,
		claimed: state.endpoint.claimTransportEventLocked(),
	}
	state.registration = lifetime.Ref{}
	return withdrawal
}

func (withdrawal transportWithdrawal) notify() {
	if !withdrawal.ref.Valid() {
		return
	}
	if withdrawal.claimed {
		// Releasing the registration can run the destruction handler inline.
		// Keep the withdrawal claimed until that release has finished.
		defer withdrawal.state.endpoint.finishTransportEvent()
	}
	defer withdrawal.ref.Release()
	if withdrawal.state.stream == nil {
		withdrawal.state.endpoint.logTransportLifecycle(LogInfo, withdrawal.state.info.Type, "shutdown", "transport withdrawn")
	}
	if withdrawal.handler != nil {
		withdrawal.handler(withdrawal.state.borrowed, TransportStateShutdown)
	}
}

func (state *transportState) finish() {
	e := state.endpoint
	e.mu.Lock()
	state.retired = true
	state.receive = nil
	handler := state.handler
	state.handler = nil
	retirement := state.datagram.Retire()
	claimed := e.claimTransportEventLocked()
	e.mu.Unlock()
	if claimed {
		defer e.finishTransportEvent()
	}
	retirement.Close()
	e.mu.Lock()
	e.transports.Delete(state)
	e.mu.Unlock()
	if handler != nil {
		handler(state.borrowed, TransportStateDestroyed)
	}
}

func (e *Endpoint) claimTransportEventLocked() bool {
	if e.closing {
		return false
	}
	e.transportEvents++
	return true
}

func (e *Endpoint) finishTransportEvent() {
	e.mu.Lock()
	e.transportEvents--
	if e.transportEvents == 0 {
		e.changed.Broadcast()
	}
	e.mu.Unlock()
}

func (e *Endpoint) waitTransportEvents() {
	e.mu.Lock()
	for e.transportEvents != 0 {
		e.changed.Wait()
	}
	e.mu.Unlock()
}

func (e *Endpoint) withdrawTransportsLocked() []transportWithdrawal {
	var withdrawals []transportWithdrawal
	for state := range e.transports.All() {
		if state.stream != nil {
			continue // Stream withdrawal follows its terminal announcement.
		}
		state.receive = nil
		if withdrawal := state.withdrawLocked(); withdrawal.ref.Valid() {
			withdrawals = append(withdrawals, withdrawal)
		}
	}
	return withdrawals
}

func (t *Transport) retainReceiveTransport() (lifetime.Ref, error) {
	if t == nil || t.state == nil {
		return lifetime.Ref{}, ErrTransportClosed
	}
	// A receive callback or owned clone already pins the resource. Its copy
	// remains valid even when graceful withdrawal bars new external Retain calls.
	state := t.state
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	ref, ok := state.resource.Retain("receive context")
	if !ok {
		return lifetime.Ref{}, ErrTransportClosed
	}
	state.externalHolds++
	state.streamIdleChangedLocked()
	return ref, nil
}

// SetLoopReceiveDelay changes the delay before reflection and returns the
// previous receive delay. A zero delay selects inline reflection.
func (t *Transport) SetLoopReceiveDelay(delay time.Duration) (previous time.Duration, err error) {
	if delay < 0 {
		return 0, errors.New("negative loop receive delay")
	}
	err = t.updateLoopOptions(func(options *loopOptions) {
		previous, options.receiveDelay = options.receiveDelay, delay
	})
	return previous, err
}

// SetLoopCompletionDelay changes the send completion delay and returns the
// previous completion delay. A zero delay selects an inline send result.
func (t *Transport) SetLoopCompletionDelay(delay time.Duration) (previous time.Duration, err error) {
	if delay < 0 {
		return 0, errors.New("negative loop completion delay")
	}
	err = t.updateLoopOptions(func(options *loopOptions) {
		previous, options.completionDelay = options.completionDelay, delay
	})
	return previous, err
}

// SetLoopDelays changes both delays atomically for subsequent sends.
func (t *Transport) SetLoopDelays(receive, completion time.Duration) error {
	if receive < 0 || completion < 0 {
		return errors.New("negative loop delay")
	}
	return t.updateLoopOptions(func(options *loopOptions) {
		options.receiveDelay, options.completionDelay = receive, completion
	})
}

// SetLoopDiscard controls whether successful sends suppress reflection and
// returns the previous setting.
func (t *Transport) SetLoopDiscard(discard bool) (previous bool, err error) {
	err = t.updateLoopOptions(func(options *loopOptions) {
		previous, options.discard = options.discard, discard
	})
	return previous, err
}

// SetLoopFailure controls simulated send failure and returns the previous
// setting. Failures use the configured completion delay.
func (t *Transport) SetLoopFailure(failure bool) (previous bool, err error) {
	err = t.updateLoopOptions(func(options *loopOptions) {
		previous, options.failure = options.failure, failure
	})
	return previous, err
}

func (t *Transport) updateLoopOptions(update func(*loopOptions)) error {
	if t == nil || t.state == nil {
		return ErrTransportClosed
	}
	e := t.state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := t.checkLoopLocked(); err != nil {
		return err
	}
	update(&t.state.options)
	return nil
}

func (t *Transport) checkLoopLocked() error {
	if t.state.info.Type != TransportLoopDatagram {
		return errors.New("operation requires a SIP datagram loop")
	}
	return t.checkTransportLocked()
}

func (t *Transport) checkTransportLocked() error {
	state := t.state
	if state.endpoint.closing {
		return ErrEndpointClosed
	}
	if state.retired || (!state.registration.Valid() && !t.ref.Valid() && !t.scoped) {
		return ErrTransportClosed
	}
	return nil
}

func (t *Transport) holdLoopLocked() (loopOptions, lifetime.Ref, error) {
	if err := t.checkLoopLocked(); err != nil {
		return loopOptions{}, lifetime.Ref{}, err
	}
	ref, ok := t.state.resource.Retain("operation")
	if !ok {
		return loopOptions{}, lifetime.Ref{}, ErrTransportClosed
	}
	return t.state.options, ref, nil
}
