package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportlistener"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

// TCPListenerOptions configures a listener and its connections. Zero timeouts
// select 10s for connect and write, 30s for initial idle and incomplete frames,
// and 60s for subsequent idle. Missing publication fields use the bound values.
type TCPListenerOptions struct {
	Published          PublishedAddress
	ConnectTimeout     time.Duration
	InitialIdleTimeout time.Duration
	IdleTimeout        time.Duration
	FrameTimeout       time.Duration
	WriteTimeout       time.Duration
	Framing            sip.Limits
	StateHandler       func(*Transport, TransportStateEvent)
}

// TCPAcquireOptions selects a connection for an outgoing use.
type TCPAcquireOptions struct {
	// Selected takes precedence over ordinary reuse and must match the peer.
	Selected *Transport
	// DisableReuse requests a new connection unless Selected is supplied.
	DisableReuse bool
}

// StreamDirection identifies how a connection was established.
type StreamDirection = transport.StreamDirection

const (
	StreamInbound  = transport.StreamInbound
	StreamOutbound = transport.StreamOutbound
)

// StreamState describes the lifetime of a stream.
type StreamState = transport.StreamState

const (
	StreamConnecting   = transport.StreamConnecting
	StreamConnected    = transport.StreamConnected
	StreamDisconnected = transport.StreamDisconnected
)

// StreamInfo snapshots the selected peer, direction and terminal error.
type StreamInfo = transport.StreamInfo

// TCPListener owns one accept chain and outbound factory. Use it by pointer.
// Closing the listener leaves established connections independent.
type TCPListener = transport.TCPListener

type tcpFactory struct {
	endpoint *Endpoint
	kind     TransportType
	options  TCPListenerOptions
	listener *TCPListener

	closed bool // protected by Endpoint.mu
}

type streamBackend interface {
	WriteStream(context.Context, []byte) socket.IOResult
	Close() error
}

type streamState struct {
	// backend is assigned at most once under Endpoint.mu, before readiness.
	backend streamBackend
	tls     *tlsTransportState
	ws      *webSocketStream
	options TCPListenerOptions
	parser  *sip.Parser
	transport.StreamLifecycle

	// Protected by Endpoint.mu. The readiness gates keep receive/send work
	// behind the established/terminal announcements respectively.
	pendingWithdrawal transportWithdrawal
	sends             transport.SendQueue[*streamSend]

	terminalDone chan struct{}
	idle         scheduler.Entry
}

// StartTCP starts an exclusive TCP listener on the selected address family.
// A zero port requests an ephemeral bind. The optional StateHandler borrows
// each connection handle and follows the callback rules of
// [Transport.SetStateHandler]. Events for distinct connections can overlap.
func (e *Endpoint) StartTCP(local netip.AddrPort, options TCPListenerOptions) (*TCPListener, error) {
	const op = "start TCP listener"
	if err := e.prepareMessage(); err != nil {
		return nil, endpointError(op, "", err)
	}
	options, err := normalizeTCPListenerOptions(options)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	kind, network, err := tcpEndpointType(local)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	conn, err := socket.ListenTCP(true, network, local)
	if err != nil {
		e.logUntracedDiagnosticError(LogError, "transport", "listen", "transport listener failed", err)
		return nil, endpointError(op, "", err)
	}
	listener, err := e.registerTCPListener(conn, kind, options)
	if err == nil {
		e.logTransportLifecycle(LogInfo, kind, "listen", "transport listener started")
	} else {
		e.logUntracedDiagnosticError(LogWarn, "transport", "listen", "transport listener refused", err)
	}
	return listener, endpointError(op, "", err)
}

func (options TCPListenerOptions) streamOptions() transport.StreamOptions {
	return transport.StreamOptions{
		Published: options.Published, ConnectTimeout: options.ConnectTimeout,
		InitialIdleTimeout: options.InitialIdleTimeout, IdleTimeout: options.IdleTimeout,
		FrameTimeout: options.FrameTimeout, WriteTimeout: options.WriteTimeout, Framing: options.Framing,
	}
}

func normalizeTCPListenerOptions(options TCPListenerOptions) (TCPListenerOptions, error) {
	common, err := options.streamOptions().Normalize()
	if err != nil {
		return TCPListenerOptions{}, err
	}
	options.ConnectTimeout, options.InitialIdleTimeout = common.ConnectTimeout, common.InitialIdleTimeout
	options.IdleTimeout, options.FrameTimeout, options.WriteTimeout = common.IdleTimeout, common.FrameTimeout, common.WriteTimeout
	return options, nil
}

func tcpEndpointType(addr netip.AddrPort) (TransportType, string, error) {
	if !addr.IsValid() {
		return TransportUnspecified, "", errors.New("TCP requires a valid IP address")
	}
	if addr.Addr().Unmap().Is4() {
		return TransportTCP, "tcp4", nil
	}
	return TransportTCP6, "tcp6", nil
}

func (e *Endpoint) registerTCPListener(conn *net.TCPListener, kind TransportType, options TCPListenerOptions) (*TCPListener, error) {
	local := conn.Addr().(*net.TCPAddr).AddrPort()
	factory := &tcpFactory{endpoint: e, kind: kind, options: options}
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, errors.Join(ErrEndpointClosed, conn.Close())
	}
	reg, err := e.io.RegisterListener(conn)
	if err != nil {
		e.mu.Unlock()
		return nil, errors.Join(streamIOError(err), conn.Close())
	}
	listener, err := transportlistener.NewTCP(reg, local, udpPublication(options.Published, local), transportlistener.Hooks{
		Withdraw: factory.withdraw,
		Closed:   func() { e.logTransportLifecycle(LogInfo, kind, "close", "transport listener closed") },
		Done:     e.finishStreamWork,
		WrapClose: func(err error) error {
			return endpointError("close TCP listener", "", err)
		},
	})
	if err != nil {
		e.mu.Unlock()
		return nil, errors.Join(err, reg.Close())
	}
	factory.listener = listener
	join, err := transportlistener.StartTCPAccept(listener, factory.accept)
	if err != nil {
		e.mu.Unlock()
		return nil, errors.Join(streamIOError(err), transportlistener.AbortTCP(listener))
	}
	e.tcpListeners = append(e.tcpListeners, factory)
	e.streamWork++
	e.mu.Unlock()
	go join()
	return listener, nil
}

func (l *tcpFactory) withdraw() {
	e := l.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if !l.closed {
		l.closed = true
		if i := slices.Index(e.tcpListeners, l); i >= 0 {
			e.tcpListeners = slices.Delete(e.tcpListeners, i, i+1)
		}
	}
}

func (l *tcpFactory) accept(_ *socket.Active, conn *net.TCPConn, peer netip.AddrPort, err error) bool {
	e := l.endpoint
	if err != nil {
		if e.logger.Permits(LogError) {
			e.mu.Lock()
			open := !l.closed && !e.closing
			e.mu.Unlock()
			if open && e.logger.Enabled(LogError) {
				category := diagnosticErrorCategory(err)
				if category != "closed" && category != "canceled" {
					e.logger.LogUntraced(LogError, "transport", "accept", "transport accept failed",
						LogString("transport", l.kind.Info().Protocol), LogErrorCategory("error", category))
				}
			}
		}
		return false
	}
	e.mu.Lock()
	if l.closed || e.closing {
		e.mu.Unlock()
		_ = conn.Close()
		return false
	}
	if err := e.checkTransportCapacityLocked(); err != nil {
		e.mu.Unlock()
		_ = conn.Close()
		e.logTransportDiagnosticError(LogWarn, l.kind, "accept", "transport connection refused", err)
		return true
	}
	reg, err := e.io.RegisterTCP(conn)
	if err != nil {
		e.mu.Unlock()
		_ = conn.Close()
		e.logTransportDiagnosticError(LogWarn, l.kind, "accept", "transport registration refused", err)
		return true
	}
	active, err := socket.Activate(reg, socket.ActiveOptions{})
	if err != nil {
		e.mu.Unlock()
		_ = reg.Close()
		e.logTransportDiagnosticError(LogWarn, l.kind, "accept", "transport activation refused", err)
		return true
	}
	state := e.newTCPStreamLocked(l, active, peer, StreamInbound)
	state.startTCPWorkersLocked(active, nil, nil)
	e.mu.Unlock()
	return true
}

// AcquireTCP admits an outbound connection or returns an independently owned
// handle to an eligible connection. Its StreamInfo can report establishment
// pending. Release the handle when finished. An invalid explicit selection
// rejects without trying a different connection.
func (e *Endpoint) AcquireTCP(peer netip.AddrPort, options TCPAcquireOptions) (*Transport, error) {
	t, err := e.acquireTCP(peer, options, true, startTCPConnector)
	e.logTransportAcquisitionError(TransportTCP, err)
	return t, endpointError("acquire TCP transport", "", err)
}

type tcpConnectFunc func(context.Context, *socket.Active, string, netip.AddrPort, netip.AddrPort, func(error)) error

func startTCPConnector(ctx context.Context, active *socket.Active, network string, peer, local netip.AddrPort, finish func(error)) error {
	_, err := active.ConnectTCP(ctx, socket.IOAsync, true, network, peer, local, func(_ *socket.Active, err error) {
		finish(err)
	})
	return err
}

func (e *Endpoint) acquireTCP(peer netip.AddrPort, options TCPAcquireOptions, logReuse bool, connect tcpConnectFunc) (*Transport, error) {
	if e == nil || e.done == nil {
		return nil, ErrEndpointClosed
	}
	kind, network, err := tcpEndpointType(peer)
	if err != nil {
		return nil, err
	}
	if peer.Port() == 0 || peer.Addr().Unmap().IsUnspecified() {
		return nil, errors.New("TCP acquisition requires a concrete peer and port")
	}
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, ErrEndpointClosed
	}
	if selected := options.Selected; selected != nil {
		state := selected.state
		if state == nil || state.endpoint != e || !state.tcpEligibleLocked(kind, peer) ||
			(!state.registration.Valid() && (!selected.ref.Valid() || state.stream.Phase() != StreamConnected)) {
			e.mu.Unlock()
			return nil, ErrTransportUnavailable
		}
		t := state.retainTransportLocked()
		e.mu.Unlock()
		if t == nil {
			return nil, ErrTransportClosed
		}
		if logReuse {
			e.logTransportLifecycle(LogDebug, kind, "reuse", "transport reused")
		}
		return t, nil
	}
	if !options.DisableReuse {
		for state := range e.transports.Streams() {
			if state.registration.Valid() && state.tcpEligibleLocked(kind, peer) {
				if t := state.retainTransportLocked(); t != nil {
					e.mu.Unlock()
					if logReuse {
						e.logTransportLifecycle(LogDebug, kind, "reuse", "transport reused")
					}
					return t, nil
				}
			}
		}
	}
	i := slices.IndexFunc(e.tcpListeners, func(l *tcpFactory) bool { return l.kind == kind && !l.closed })
	if i < 0 {
		e.mu.Unlock()
		return nil, fmt.Errorf("no matching TCP listener: %w", ErrTransportUnavailable)
	}
	if err := e.checkTransportCapacityLocked(); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	listener := e.tcpListeners[i]
	reg, err := e.io.RegisterConnect()
	if err != nil {
		e.mu.Unlock()
		return nil, streamIOError(err)
	}
	active, err := socket.Activate(reg, socket.ActiveOptions{})
	if err != nil {
		e.mu.Unlock()
		return nil, errors.Join(err, reg.Close())
	}
	ctx, cancel := context.WithTimeout(context.Background(), listener.options.ConnectTimeout)
	result := make(chan error, 1)
	local := netip.AddrPortFrom(listener.listener.LocalAddr().Addr(), 0)
	if err := connect(ctx, active, network, peer, local, func(err error) { result <- err }); err != nil {
		e.mu.Unlock()
		cancel()
		return nil, &logging.OwnedError{Primary: streamIOError(err), Secondary: active.Close()}
	}
	state := e.newTCPStreamLocked(listener, active, peer, StreamOutbound)
	t := state.retainTransportLocked()
	state.startTCPWorkersLocked(active, result, cancel)
	e.mu.Unlock()
	return t, nil
}

func streamIOError(err error) error {
	if errors.Is(err, socket.ErrIOCapacity) {
		return &logging.OwnedError{Primary: ErrEndpointCapacity, Secondary: err}
	}
	return err
}

func (state *transportState) tcpEligibleLocked(kind TransportType, peer netip.AddrPort) bool {
	stream := state.stream
	return !state.retired && state.info.Type == kind && stream != nil &&
		stream.Phase() != StreamDisconnected && stream.Peer().Port() == peer.Port() &&
		stream.Peer().Addr().Unmap() == peer.Addr().Unmap()
}

func (e *Endpoint) newTCPStreamLocked(l *tcpFactory, active *socket.Active, peer netip.AddrPort, direction StreamDirection) *transportState {
	options := l.options
	options.StateHandler = nil
	state := &transportState{
		endpoint: e, info: l.kind.Info(), published: l.listener.PublishedAddr(), handler: l.options.StateHandler,
		stream: &streamState{
			backend: active, options: options, parser: e.parser,
			StreamLifecycle: transport.NewStreamLifecycle(peer, direction), terminalDone: make(chan struct{}),
		},
	}
	if direction == StreamInbound {
		state.local, _ = active.TCPAddresses()
	}
	e.publishTransportLocked(state)

	return state
}

func (state *transportState) startTCPWorkersLocked(active *socket.Active, result <-chan error, cancel context.CancelFunc) {
	state.startStreamWorkerLocked("stream writer", state.runStreamSends)
	state.startStreamWorkerLocked("stream reader", func() {
		if cancel != nil {
			defer cancel()
		}
		defer state.disconnectStream(net.ErrClosed)
		if result != nil {
			select {
			case err := <-result:
				cancel()
				if err != nil {
					state.disconnectStream(err)
					return
				}
			case <-active.Done():
				state.disconnectStream(net.ErrClosed)
				return
			}
		}
		local, _ := active.TCPAddresses()
		if state.announceStreamConnected(local) {
			state.disconnectStreamMode(state.readSIPStream(), true)
		}
	})
}

func (state *transportState) startStreamWorkerLocked(owner string, work func()) {
	e := state.endpoint
	hold, ok := state.resource.Retain(owner)
	if !ok {
		return
	}
	e.streamWork++
	go func() {
		defer e.finishStreamWork()
		defer hold.Release()
		work()
	}()
}

func (e *Endpoint) finishStreamWork() {
	e.mu.Lock()
	e.streamWork--
	e.changed.Broadcast()
	e.mu.Unlock()
}

func (e *Endpoint) waitStreamWork() {
	e.mu.Lock()
	for e.streamWork != 0 {
		e.changed.Wait()
	}
	e.mu.Unlock()
}

// StreamInfo returns a synchronized stream snapshot. Its second result is
// false for a nonstream transport or an invalid handle.
func (t *Transport) StreamInfo() (StreamInfo, bool) {
	if t == nil || t.state == nil || t.state.stream == nil {
		return StreamInfo{}, false
	}
	state := t.state
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	stream := state.stream
	return stream.Info(), true
}

// ForceShutdown closes a stream and waits for its terminal state and withdrawal
// notifications. Existing retained handles can still inspect its final state.
// Call outside this transport's state, receive and send callbacks.
func (t *Transport) ForceShutdown() error {
	const op = "force transport shutdown"
	if t == nil || t.state == nil {
		return endpointError(op, "", ErrTransportClosed)
	}
	state := t.state
	if state.stream == nil {
		return endpointError(op, "", ErrTransportUnavailable)
	}
	state.disconnectStream(net.ErrClosed)
	<-state.stream.terminalDone
	return nil
}

func (state *transportState) announceStreamConnected(local netip.AddrPort) (ready bool) {
	stream := state.stream
	e := state.endpoint
	e.mu.Lock()
	for stream.Announcing() && stream.Phase() != StreamDisconnected && !e.closing {
		e.changed.Wait()
	}
	if stream.Phase() == StreamDisconnected || e.closing {
		e.mu.Unlock()
		return false
	}
	state.local = local
	stream.BeginConnected(time.Now())
	if stream.ws != nil {
		stream.ws.established = true
	}
	if stream.tls != nil {
		stream.tls.established = true
	}
	handler := state.handler
	e.changed.Broadcast()
	e.mu.Unlock()
	defer func() {
		state.endStreamAnnouncement(true)
		e.mu.Lock()
		ready = stream.Ready() && stream.Phase() == StreamConnected && !e.closing
		e.mu.Unlock()
		e.logTransportLifecycle(LogDebug, state.info.Type, "connect", "transport connected")
	}()
	if handler != nil {
		handler(state.borrowed, TransportStateConnected)
	}
	return true
}

func (state *transportState) shutdownStream() {
	e := state.endpoint
	e.mu.Lock()
	stream := state.stream
	if stream.Phase() == StreamDisconnected {
		e.mu.Unlock()
		return
	}
	withdrawal := state.withdrawLocked()
	if !withdrawal.ref.Valid() {
		e.mu.Unlock()
		return
	}
	if stream.Announcing() {
		// In particular, a Connected handler may withdraw its own transport.
		// Keep the event ordered without waiting on that same handler.
		stream.pendingWithdrawal = withdrawal
		e.mu.Unlock()
		return
	}
	stream.BeginWithdrawal()
	e.mu.Unlock()
	defer func() {
		state.endStreamAnnouncement(false)
		e.logTransportLifecycle(LogDebug, state.info.Type, "shutdown", "transport withdrawn")
	}()
	withdrawal.notify()
}

func (state *transportState) endStreamAnnouncement(connected bool) {
	e := state.endpoint
	stream := state.stream
	e.mu.Lock()
	pending := stream.pendingWithdrawal
	stream.pendingWithdrawal = transportWithdrawal{}
	if pending.ref.Valid() {
		e.mu.Unlock()
		defer func() {
			state.endStreamAnnouncement(connected)
			e.logTransportLifecycle(LogDebug, state.info.Type, "shutdown", "transport withdrawn")
		}()
		pending.notify()
		return
	}
	stream.EndAnnouncement(connected)
	state.streamIdleChangedLocked()
	e.changed.Broadcast()
	e.mu.Unlock()
}

type streamTermination struct {
	state      *transportState
	handler    func(*Transport, TransportStateEvent)
	withdrawal transportWithdrawal
	hold       lifetime.Ref
	backend    streamBackend
	connect    *tlsConnectWork
	orderly    bool
	connecting bool
	receiving  bool
	idle       bool
	cause      error
}

func (state *transportState) claimStreamTerminationLocked(cause error) streamTermination {
	return state.claimStreamTerminationModeLocked(cause, false)
}

func (state *transportState) claimStreamTerminationModeLocked(cause error, orderly bool) streamTermination {
	stream := state.stream
	if stream.Phase() == StreamDisconnected {
		return streamTermination{}
	}
	hold, ok := state.resource.Retain("stream retirement")
	if !ok {
		return streamTermination{}
	}
	e := state.endpoint
	if e.closing {
		// Store both causes without invoking the caller's error methods.
		cause = &logging.OwnedError{Primary: ErrEndpointClosed, Secondary: cause}
	}
	if cause == nil {
		cause = net.ErrClosed
	}
	orderly = orderly && !e.closing && (stream.tls != nil || stream.ws != nil) && stream.Phase() == StreamConnected &&
		stream.backend != nil
	var connect *tlsConnectWork
	if stream.tls != nil && stream.backend == nil {
		connect = stream.tls.connect
	}
	connecting := stream.Phase() == StreamConnecting && stream.tls == nil && !e.closing
	stream.Disconnect(cause, orderly)
	if stream.ws != nil && (e.closing || !transport.WebSocketPeerClosed(cause)) {
		state.dropWebSocketFramesLocked()
	}
	e.timers.Cancel(&stream.idle)
	e.streamWork++
	e.changed.Broadcast()
	return streamTermination{
		state: state, handler: state.handler, withdrawal: state.withdrawLocked(),
		hold: hold, backend: stream.backend, connect: connect, orderly: orderly, connecting: connecting, cause: cause,
	}
}

func (state *transportState) disconnectStream(cause error) {
	state.disconnectStreamMode(cause, false)
}

func (state *transportState) disconnectStreamMode(cause error, receiving bool) {
	e := state.endpoint
	e.mu.Lock()
	terminal := state.claimStreamTerminationLocked(cause)
	var abort streamBackend
	if terminal.state == nil && state.stream.OrderlyClosing() {
		// A forced shutdown or fatal write can supersede an orderly close.
		// Wake its owner without waiting for this writer to release its lane.
		state.stream.AbortOrderlyClose()
		abort = state.stream.backend
		e.changed.Broadcast()
	}
	e.mu.Unlock()
	if abort != nil {
		_ = abort.Close()
	}
	if terminal.state != nil {
		terminal.receiving = receiving
		terminal.run()
	}
}

func (terminal streamTermination) run() {
	state := terminal.state
	stream := state.stream
	e := state.endpoint
	defer e.finishStreamWork()
	defer terminal.hold.Release()
	defer func() {
		e.mu.Lock()
		stream.PublishTerminal()
		close(stream.terminalDone)
		e.changed.Broadcast()
		e.mu.Unlock()
		terminal.logOutcome()
	}()
	if terminal.connect != nil {
		terminal.connect.cancel()
		// Negotiation owns a raw connection until it either transfers it or
		// retires. Wait for recorded diagnostics and closure of any late success.
		<-terminal.connect.done
	}
	if terminal.backend != nil {
		if terminal.orderly && state.waitOrderlyStreamClose() {
			ctx, cancel := context.WithTimeout(context.Background(), stream.options.WriteTimeout)
			if stream.ws != nil {
				_ = stream.ws.conn.CloseGracefully(ctx)
			} else {
				_ = terminal.backend.(*socket.TLSStream).CloseGracefully(ctx)
			}
			cancel()
		}
		_ = terminal.backend.Close()
	}
	e.mu.Lock()
	for stream.Announcing() {
		e.changed.Wait()
	}
	e.mu.Unlock()
	defer terminal.withdrawal.notify()
	if terminal.handler != nil {
		terminal.handler(state.borrowed, TransportStateDisconnected)
	}
}

// logOutcome runs after the terminal notification gate is released.
func (terminal streamTermination) logOutcome() {
	state := terminal.state
	logger := state.endpoint.logger
	if !logger.Permits(LogError) {
		return
	}
	level, component, operation, message := LogDebug, "transport", "disconnect", "transport disconnected"
	category := ""
	if terminal.idle {
		category = "idle_timeout"
	} else if terminal.connecting || terminal.receiving {
		category = diagnosticErrorCategory(terminal.cause)
		switch {
		case terminal.connecting && category == "local_failure":
			level, operation, message = LogError, "connect", "TCP connect failed"
		case terminal.receiving && category == "capacity":
			level, component, operation, message = LogWarn, "sip", "frame", "SIP frame budget exceeded"
		case terminal.receiving && category == "local_failure":
			level, operation, message = LogError, "receive", "transport receive failed"
		}
	}
	if logger.Enabled(level) {
		if category == "" {
			category = diagnosticErrorCategory(terminal.cause)
		}
		logger.LogUntraced(level, component, operation, message,
			LogString("transport", state.info.Protocol), LogErrorCategory("error", category))
	}
}

// waitOrderlyStreamClose leaves the admitted writer its existing deadline.
// New writes cannot enter after the terminal claim. The writer releases its
// lane before waiting for terminal notification on failure.
func (state *transportState) waitOrderlyStreamClose() bool {
	e := state.endpoint
	stream := state.stream
	e.mu.Lock()
	defer e.mu.Unlock()
	for stream.OrderlyClosing() && stream.sends.Writing() && !e.closing {
		e.changed.Wait()
	}
	if e.closing && stream.OrderlyClosing() {
		stream.AbortOrderlyClose()
		e.changed.Broadcast()
	}
	return stream.OrderlyClosing()
}

func (e *Endpoint) closeStreams() {
	e.mu.Lock()
	streams := e.transports.StreamSnapshot()
	e.mu.Unlock()
	for _, state := range streams {
		// The terminal claim adds the endpoint cause while admission is closed.
		state.disconnectStream(nil)
	}
}

func (state *transportState) streamReadActivity() error {
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	stream := state.stream
	if e.closing {
		return ErrEndpointClosed
	}
	if stream.Phase() != StreamConnected {
		return stream.Err()
	}
	if stream.Activity(time.Now()) {
		// First activity switches the timeout profile. General idle can be
		// shorter than the previous initial timeout.
		e.timers.Cancel(&stream.idle)
	}
	state.streamIdleChangedLocked()
	return stream.Err()
}

func (state *transportState) streamWriteActivity() {
	_ = state.streamReadActivity()
}

func (state *transportState) claimStreamReceive() (func(), bool) {
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	stream := state.stream
	if e.closing || stream.Phase() != StreamConnected || !stream.Ready() {
		return nil, false
	}
	hold, ok := state.resource.Retain("stream receive")
	if !ok {
		return nil, false
	}
	return func() { hold.Release() }, true
}

// streamIdleChangedLocked reconciles eligibility after connection setup,
// activity, or a change in owned handles or accepted sends. It must not
// invoke callbacks. An already scheduled expiry rechecks its deadline.
func (state *transportState) streamIdleChangedLocked() {
	e := state.endpoint
	stream := state.stream
	if stream == nil {
		return
	}
	if e.closing || stream.Phase() == StreamDisconnected || state.externalHolds != 0 ||
		stream.sends.Len() != 0 || stream.sends.Writing() {
		e.timers.Cancel(&stream.idle)
		return
	}
	if !state.registration.Valid() {
		if terminal := state.claimStreamTerminationModeLocked(net.ErrClosed, true); terminal.state != nil {
			go terminal.run()
		}
		return
	}
	if stream.Phase() != StreamConnected || !stream.Ready() || stream.idle.Active() {
		return
	}
	state.scheduleStreamIdleLocked()
}

func (state *transportState) streamIdleDeadlineLocked() time.Time {
	stream := state.stream
	return stream.IdleDeadline(stream.options.streamOptions())
}

func (state *transportState) scheduleStreamIdleLocked() {
	scheduler := state.endpoint.timers
	// Worker and terminal holds own the transport. If cancellation races
	// the timer claim, the callback rechecks eligibility under Endpoint.mu.
	delay := max(0, time.Until(state.streamIdleDeadlineLocked()))
	if !scheduler.Schedule(&state.stream.idle, delay, nil, state.expireStreamIdle) {
		if terminal := state.claimStreamTerminationLocked(ErrEndpointCapacity); terminal.state != nil {
			go terminal.run()
		}
	}
}

func (state *transportState) expireStreamIdle(*scheduler.Scheduler, *scheduler.Entry) {
	e := state.endpoint
	e.mu.Lock()
	stream := state.stream
	if e.closing || stream.Phase() != StreamConnected || !stream.Ready() ||
		state.externalHolds != 0 || stream.sends.Len() != 0 || stream.sends.Writing() {
		e.mu.Unlock()
		return
	}
	if time.Until(state.streamIdleDeadlineLocked()) > 0 {
		state.streamIdleChangedLocked()
		e.mu.Unlock()
		return
	}
	terminal := state.claimStreamTerminationModeLocked(fmt.Errorf("SIP stream idle timeout: %w", context.DeadlineExceeded), true)
	terminal.idle = true
	e.mu.Unlock()
	if terminal.state != nil {
		terminal.run()
	}
}
