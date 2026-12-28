package endpoint

import (
	"errors"
	"net"
	"net/netip"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/transport"
)

// ErrTransportUnavailable indicates that a transport cannot perform the
// requested operation in its current state.
var ErrTransportUnavailable = transport.ErrUnavailable

// UDPPauseMode controls ownership of the socket after pausing UDP.
type UDPPauseMode = transport.UDPPauseMode

const (
	// UDPPauseRetainSocket leaves the bound socket available to WithPausedUDP.
	UDPPauseRetainSocket = transport.UDPPauseRetainSocket
	// UDPPauseCloseSocket closes the socket and clears the local address.
	UDPPauseCloseSocket = transport.UDPPauseCloseSocket
)

// UDPRestartOptions chooses the next socket and its SIP publication.
type UDPRestartOptions = transport.UDPRestartOptions

// PauseUDP stops new SIP sends and receives and waits for admitted socket work
// to drain. Call it outside transport callbacks, without locks needed by a
// receive callback or direct socket use, and serialize it with restart.
func (t *Transport) PauseUDP(mode UDPPauseMode) error {
	const op = "pause UDP transport"
	if mode != UDPPauseRetainSocket && mode != UDPPauseCloseSocket {
		return endpointError(op, "", errors.New("invalid UDP pause mode"))
	}
	state, hold, err := t.beginUDPTransition(transport.UDPActive, transport.UDPPausing)
	if err != nil {
		return endpointError(op, "", err)
	}
	defer state.finishUDPWork(hold)
	err = state.pauseUDP(mode)
	if err == nil {
		state.endpoint.logTransportLifecycle(LogInfo, state.info.Type, "pause", "transport paused")
	} else {
		state.endpoint.logUntracedDiagnosticError(LogWarn, "transport", "pause", "transport pause failed", err)
	}
	return endpointError(op, "", err)
}

func (state *transportState) pauseUDP(mode UDPPauseMode) error {
	e := state.endpoint
	e.mu.Lock()
	reg := state.datagram.Registration()
	e.mu.Unlock()

	if mode == UDPPauseCloseSocket {
		return state.closePausedRegistration(reg, nil)
	}
	if err := reg.QuiesceUDP(); err != nil {
		return state.closePausedRegistration(reg, err)
	}
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return ErrEndpointClosed
	}
	if err := state.datagram.RetainPausedSocket(); err != nil {
		e.mu.Unlock()
		return state.closePausedRegistration(reg, err)
	}
	e.changed.Broadcast()
	e.mu.Unlock()
	return nil
}

func (state *transportState) closePausedRegistration(reg *socket.Registration, cause error) error {
	closeErr := transport.CloseUDPRegistration(reg)
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return errors.Join(ErrEndpointClosed, cause, closeErr)
	}
	state.datagram.PauseClosed()
	state.local = netip.AddrPort{}
	e.changed.Broadcast()
	return errors.Join(cause, closeErr)
}

// WithPausedUDP borrows the retained raw UDP socket for one callback, with
// SIP I/O suspended. The callback may use datagram I/O and set deadlines.
// Leave the socket open and discard its pointer on return. Do not call pause,
// restart, or endpoint close from this callback. Endpoint closure can
// interrupt the borrowed socket and waits for the callback to finish.
func (t *Transport) WithPausedUDP(use func(*net.UDPConn) error) error {
	const op = "borrow paused UDP socket"
	if use == nil {
		return endpointError(op, "", errors.New("paused UDP borrow requires a callback"))
	}
	if t == nil || t.state == nil {
		return endpointError(op, "", ErrTransportClosed)
	}
	state := t.state
	ref, conn, err := t.claimPausedUDP()
	if err != nil {
		return endpointError(op, "", err)
	}
	defer state.finishUDPWork(ref)
	defer func() {
		e := state.endpoint
		e.mu.Lock()
		state.datagram.EndBorrow()
		e.changed.Broadcast()
		e.mu.Unlock()
	}()
	return endpointError(op, "", use(conn))
}

func (t *Transport) claimPausedUDP() (lifetime.Ref, *net.UDPConn, error) {
	state := t.state
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := t.checkTransportLocked(); err != nil {
		return lifetime.Ref{}, nil, err
	}
	if !state.datagram.Borrowable() {
		return lifetime.Ref{}, nil, ErrTransportUnavailable
	}
	ref, ok := state.resource.Retain("paused UDP borrow")
	if !ok {
		return lifetime.Ref{}, nil, ErrTransportClosed
	}
	conn := state.datagram.BeginBorrow()
	e.udpWork++
	return ref, conn, nil
}

// RestartUDP resumes a paused transport on the selected socket. It waits for
// any paused-socket borrow already in progress. Call it outside transport
// callbacks, without locks needed by a receive callback or direct socket use.
// Serialize with pause. Failed replacement preserves the
// earlier paused socket and leaves a supplied socket with the caller.
func (t *Transport) RestartUDP(options UDPRestartOptions) error {
	const op = "restart UDP transport"
	plan, err := transport.PlanUDPRestart(options)
	if err != nil {
		return endpointError(op, "", err)
	}
	state, hold, err := t.beginUDPTransition(transport.UDPPaused, transport.UDPRestarting)
	if err != nil {
		return endpointError(op, "", err)
	}
	defer state.finishUDPWork(hold)
	err = state.restartUDP(plan)
	if err == nil {
		state.endpoint.logTransportLifecycle(LogInfo, state.info.Type, "restart", "transport restarted")
	} else {
		state.endpoint.logUntracedDiagnosticError(LogWarn, "transport", "restart", "transport restart failed", err)
	}
	return endpointError(op, "", err)
}

func (state *transportState) restartUDP(plan transport.UDPRestartPlan) (err error) {
	e := state.endpoint
	defer func() {
		if err != nil {
			e.mu.Lock()
			state.datagram.RestartFailed()
			e.changed.Broadcast()
			e.mu.Unlock()
		}
	}()
	e.mu.Lock()
	for state.datagram.Borrowed() {
		e.changed.Wait()
	}
	if e.closing {
		e.mu.Unlock()
		return ErrEndpointClosed
	}
	old, oldPublished := state.datagram.PausedSocket(), state.published
	e.mu.Unlock()

	prepared, err := plan.Prepare(state.info.Family, old, oldPublished)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = prepared.Abort(err)
		}
	}()
	reuse := prepared.ReusesSocket()

	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return ErrEndpointClosed
	}
	reg, err := state.registerUDPReadersLocked(prepared.Socket)
	if err != nil {
		e.mu.Unlock()
		return err
	}
	state.datagram.Install(reg, reuse)
	state.local, state.published = prepared.Local, prepared.Published
	e.changed.Broadcast()
	e.mu.Unlock()
	if old != nil && !reuse {
		_ = old.Close()
	}
	return nil
}

func (t *Transport) beginUDPTransition(from, to transport.UDPPhase) (*transportState, lifetime.Ref, error) {
	if t == nil || t.state == nil {
		return nil, lifetime.Ref{}, ErrTransportClosed
	}
	state := t.state
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := t.checkTransportLocked(); err != nil {
		return nil, lifetime.Ref{}, err
	}
	if (state.info.Type != TransportUDP && state.info.Type != TransportUDP6) || state.datagram.Phase() != from {
		return nil, lifetime.Ref{}, ErrTransportUnavailable
	}
	ref, ok := state.resource.Retain("UDP transition")
	if !ok {
		return nil, lifetime.Ref{}, ErrTransportClosed
	}
	state.datagram.StartTransition(to)
	e.udpWork++
	e.changed.Broadcast()
	return state, ref, nil
}

func (state *transportState) checkUDPGenerationLocked(reg *socket.Registration) error {
	if state.endpoint.closing {
		return ErrEndpointClosed
	}
	if !state.datagram.Active() || state.datagram.Registration() != reg {
		return ErrTransportUnavailable
	}
	return nil
}

func (state *transportState) finishUDPWork(ref lifetime.Ref) {
	e := state.endpoint
	defer func() {
		e.mu.Lock()
		e.udpWork--
		e.changed.Broadcast()
		e.mu.Unlock()
	}()
	ref.Release()
}

// detachPausedUDPLocked transfers closing responsibility to Endpoint.Close.
// A concurrent final release waits for the recorded close before destruction.
func (e *Endpoint) detachPausedUDPLocked() []transport.UDPPausedRetirement {
	var sockets []transport.UDPPausedRetirement
	for state := range e.transports.All() {
		if retirement, ok := state.datagram.ClaimPausedRetirement(); ok {
			sockets = append(sockets, retirement)
		}
	}
	return sockets
}

func (e *Endpoint) waitUDPWork() {
	e.mu.Lock()
	for e.udpWork != 0 {
		e.changed.Wait()
	}
	e.mu.Unlock()
}
