package endpoint

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportlistener"
	"github.com/sipforge/sipforge-go/internal/transportpolicy"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

// TLSListenerOptions configures a TLS listener and its connection factory.
// Server is required. DefaultClient supplies the outgoing policy for
// acquisitions that omit a policy. EstablishTimeout bounds outgoing connect
// and handshake together and defaults to 30 seconds. Per-policy handshake
// caps still apply. The other deadlines and publication defaults follow TCP.
type TLSListenerOptions struct {
	Server             TLSServerOptions
	DefaultClient      *TLSClientPolicy
	Published          PublishedAddress
	EstablishTimeout   time.Duration
	InitialIdleTimeout time.Duration
	IdleTimeout        time.Duration
	FrameTimeout       time.Duration
	WriteTimeout       time.Duration
	Framing            sip.Limits
	StateHandler       func(*Transport, TransportStateEvent)
	// AcceptFailed reports a locally rejected incoming socket. Return before
	// waiting for this listener or its endpoint to close.
	AcceptFailed func(TLSAcceptFailure)
}

// TLSAcquireOptions selects a locally initiating authenticated connection.
// An eligible Selected handle takes precedence over ordinary reuse. Policy,
// when supplied, must match the selected transport's immutable policy.
type TLSAcquireOptions struct {
	Policy       *TLSClientPolicy
	Selected     *Transport
	DisableReuse bool
	// ReferenceIdentity optionally requires an explicitly selected
	// connection's policy to verify this DNS name or IP address.
	ReferenceIdentity string
}

// TLSAcceptFailure describes one failed local accept or negotiation. Info is
// independent of listener and socket lifetime.
type TLSAcceptFailure struct {
	Info TLSInfo
	Err  error
}

// TLSListener owns a serial authenticated accept loop and an outgoing factory.
type TLSListener = transport.TLSListener

type tlsFactory struct {
	endpoint      *Endpoint
	listener      *TLSListener
	kind          TransportType
	options       TCPListenerOptions
	defaultClient *socket.TLSClientPolicy
	acceptFailed  func(TLSAcceptFailure)

	closed bool // protected by Endpoint.mu
}

type tlsTransportState struct {
	policy  *socket.TLSClientPolicy
	connect *tlsConnectWork // present for outgoing negotiation

	established bool // local publication, protected by Endpoint.mu
}

type tlsConnectWork struct {
	attempt *socket.TLSAttempt
	cancel  context.CancelFunc
	done    chan struct{}
}

// StartTLS binds a TLS listener and registers its factory for the selected
// IP family. A zero port requests an ephemeral bind. The listener retries
// temporary raw accept capacity pressure while it remains registered. The
// configured StateHandler follows the callback rules of [Transport.SetStateHandler].
func (e *Endpoint) StartTLS(local netip.AddrPort, options TLSListenerOptions) (*TLSListener, error) {
	l, err := e.startTLS(local, options)
	if err != nil {
		e.logUntracedDiagnosticError(LogError, "transport", "listen", "transport listener failed", err)
		return nil, endpointError("start TLS listener", "", err)
	}
	e.logTransportLifecycle(LogInfo, l.kind, "listen", "transport listener started")
	return l.listener, nil
}

func (e *Endpoint) startTLS(local netip.AddrPort, options TLSListenerOptions) (*tlsFactory, error) {
	if err := e.prepareMessage(); err != nil {
		return nil, err
	}
	kind, network, err := tlsEndpointType(local)
	if err != nil {
		return nil, err
	}
	establish := options.EstablishTimeout
	if establish == 0 {
		establish = 30 * time.Second
	}
	common, err := normalizeTCPListenerOptions(TCPListenerOptions{
		Published: options.Published, ConnectTimeout: establish,
		InitialIdleTimeout: options.InitialIdleTimeout, IdleTimeout: options.IdleTimeout,
		FrameTimeout: options.FrameTimeout, WriteTimeout: options.WriteTimeout,
		Framing: options.Framing, StateHandler: options.StateHandler,
	})
	if err != nil {
		return nil, err
	}
	var clientPolicy *socket.TLSClientPolicy
	if options.DefaultClient != nil {
		clientPolicy = transportpolicy.Backend((*transportpolicy.Client)(options.DefaultClient))
		if clientPolicy == nil {
			return nil, errors.New("invalid default TLS client policy")
		}
	}
	serverPolicy, err := newTLSServerPolicy(options.Server)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, ErrEndpointClosed
	}
	// Own the bind while outside the endpoint lock.
	e.streamWork++
	e.mu.Unlock()
	defer e.finishStreamWork()
	raw, err := e.tls.Listen(serverPolicy, network, local)
	if err != nil {
		e.mu.Lock()
		closing := e.closing
		e.mu.Unlock()
		if closing {
			err = errors.Join(ErrEndpointClosed, err)
		}
		return nil, streamIOError(err)
	}
	l := &tlsFactory{
		endpoint: e, kind: kind, options: common,
		defaultClient: clientPolicy, acceptFailed: options.AcceptFailed,
	}
	listener, run := transportlistener.NewTLS(
		raw, udpPublication(options.Published, raw.Addr()),
		transportlistener.Hooks{
			Withdraw: l.withdraw,
			Closed:   func() { e.logTransportLifecycle(LogInfo, kind, "close", "transport listener closed") },
			Done:     e.finishStreamWork,
			WrapClose: func(err error) error {
				return endpointError("close TLS listener", "", err)
			},
		},
		l.publishAccepted,
		func(info socket.TLSInfo, result socket.TLSResult) {
			l.reportAcceptFailure(info, tlsResultError(result))
		},
		func(info socket.TLSInfo, err error) {
			if !errors.Is(err, ErrTransportClosed) && !errors.Is(err, ErrEndpointClosed) {
				e.logTransportDiagnosticError(LogWarn, kind, "accept", "transport publication refused", err)
			}
			l.reportAcceptFailure(info, err)
		},
	)
	l.listener = listener
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, errors.Join(ErrEndpointClosed, transportlistener.AbortTLS(l.listener))
	}
	e.tlsListeners = append(e.tlsListeners, l)
	e.streamWork++
	e.mu.Unlock()
	go run()
	return l, nil
}

func tlsEndpointType(addr netip.AddrPort) (TransportType, string, error) {
	kind, network, err := tcpEndpointType(addr)
	if err != nil {
		return TransportUnspecified, "", err
	}
	if kind == TransportTCP {
		return TransportTLS, network, nil
	}
	return TransportTLS6, network, nil
}

func (l *tlsFactory) withdraw() {
	e := l.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if !l.closed {
		l.closed = true
		if i := slices.Index(e.tlsListeners, l); i >= 0 {
			e.tlsListeners = slices.Delete(e.tlsListeners, i, i+1)
		}
	}
}

func tlsResultError(result socket.TLSResult) error {
	// Trust the socket owner's capacity classification without walking a
	// chain that can contain application verifier errors.
	if result.CapacityExceeded {
		return &logging.OwnedError{Primary: ErrEndpointCapacity, Secondary: result.Err}
	}
	return result.Err
}

func (l *tlsFactory) reportAcceptFailure(info socket.TLSInfo, err error) {
	e := l.endpoint
	e.mu.Lock()
	open := !l.closed && !e.closing
	e.mu.Unlock()
	if open && l.acceptFailed != nil {
		info.Established = false
		l.acceptFailed(TLSAcceptFailure{Info: transportpolicy.Project(info), Err: err})
	}
}

func (l *tlsFactory) publishAccepted(raw *socket.TLSStream, info socket.TLSInfo) error {
	e := l.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if l.closed {
		return ErrTransportClosed
	}
	if err := e.checkTransportCapacityLocked(); err != nil {
		return err
	}
	state := e.newTLSStreamLocked(l, info.Peer, StreamInbound, &tlsTransportState{})
	state.local, state.stream.backend = info.Local, raw
	state.startStreamWorkerLocked("stream writer", state.runStreamSends)
	state.startStreamWorkerLocked("stream reader", func() {
		defer state.finishTLSRead(net.ErrClosed, false)
		state.runEstablishedTLS(raw, info, nil)
	})
	return nil
}

// AcquireTLS admits outgoing negotiation or returns a retained connection
// matching the requested peer and immutable client policy. Its StreamInfo
// can report negotiation pending. Release the handle when finished.
func (e *Endpoint) AcquireTLS(peer netip.AddrPort, options TLSAcquireOptions) (*Transport, error) {
	t, err := e.acquireTLS(peer, options, true)
	e.logTransportAcquisitionError(TransportTLS, err)
	return t, endpointError("acquire TLS transport", "", err)
}

func (e *Endpoint) acquireTLS(peer netip.AddrPort, options TLSAcquireOptions, logReuse bool) (*Transport, error) {
	if e == nil || e.done == nil {
		return nil, ErrEndpointClosed
	}
	kind, network, err := tlsEndpointType(peer)
	if err != nil {
		return nil, err
	}
	if peer.Port() == 0 || peer.Addr().Unmap().IsUnspecified() {
		return nil, errors.New("TLS acquisition requires a concrete peer and port")
	}
	if options.ReferenceIdentity != "" && options.Selected == nil {
		return nil, ErrUnsuitableTransport
	}
	var policy *socket.TLSClientPolicy
	if options.Policy != nil {
		policy = transportpolicy.Backend((*transportpolicy.Client)(options.Policy))
		if policy == nil {
			return nil, errors.New("invalid TLS client policy")
		}
	}
	reused := false
	e.mu.Lock()
	defer func() {
		e.mu.Unlock()
		if reused && logReuse {
			e.logTransportLifecycle(LogDebug, kind, "reuse", "transport reused")
		}
	}()
	if e.closing {
		return nil, ErrEndpointClosed
	}
	if selected := options.Selected; selected != nil {
		state := selected.state
		if state == nil || state.endpoint != e || !state.tlsEligibleLocked(kind, peer, policy) ||
			(!state.registration.Valid() && (!selected.ref.Valid() || state.stream.Phase() != StreamConnected)) {
			return nil, ErrTransportUnavailable
		}
		if options.ReferenceIdentity != "" && !state.stream.tls.policy.MatchesReference(options.ReferenceIdentity) {
			return nil, ErrUnsuitableTransport
		}
		if t := state.retainTransportLocked(); t != nil {
			reused = true
			return t, nil
		}
		return nil, ErrTransportClosed
	}
	i := slices.IndexFunc(e.tlsListeners, func(l *tlsFactory) bool {
		return l.kind == kind && !l.closed && (policy != nil || l.defaultClient != nil)
	})
	var listener *tlsFactory
	if i >= 0 {
		listener = e.tlsListeners[i]
		if policy == nil {
			policy = listener.defaultClient
		}
	}
	if policy != nil && !options.DisableReuse {
		for state := range e.transports.Streams() {
			if state.registration.Valid() && state.tlsEligibleLocked(kind, peer, policy) {
				if t := state.retainTransportLocked(); t != nil {
					reused = true
					return t, nil
				}
			}
		}
	}
	if listener == nil {
		return nil, fmt.Errorf("no matching TLS listener: %w", ErrTransportUnavailable)
	}
	if err := e.checkTransportCapacityLocked(); err != nil {
		return nil, err
	}
	return e.dialTLSLocked(listener, policy, network, peer)
}

func (state *transportState) tlsEligibleLocked(kind TransportType, peer netip.AddrPort, policy *socket.TLSClientPolicy) bool {
	if !state.tcpEligibleLocked(kind, peer) {
		return false
	}
	stream := state.stream
	return stream.tls != nil && stream.Direction() == StreamOutbound &&
		(policy == nil || policy == stream.tls.policy)
}

func (e *Endpoint) dialTLSLocked(l *tlsFactory, policy *socket.TLSClientPolicy, network string, peer netip.AddrPort) (*Transport, error) {
	ctx, cancel := context.WithTimeout(context.Background(), l.options.ConnectTimeout)
	results := make(chan socket.TLSResult, 1)
	local := netip.AddrPortFrom(l.listener.LocalAddr().Addr(), 0)
	attempt, _, _, err := e.tls.Dial(ctx, policy, network, peer, local, socket.IOAsync,
		func(_ *socket.TLSAttempt, result socket.TLSResult) { results <- result })
	if err != nil {
		cancel()
		return nil, streamIOError(err)
	}
	connect := &tlsConnectWork{attempt: attempt, cancel: cancel, done: make(chan struct{})}
	state := e.newTLSStreamLocked(l, peer, StreamOutbound, &tlsTransportState{policy: policy, connect: connect})
	t := state.retainTransportLocked()
	state.startStreamWorkerLocked("stream writer", state.runStreamSends)
	state.startStreamWorkerLocked("stream reader", func() {
		state.finishTLSDial(connect, <-results)
	})
	return t, nil
}

func (e *Endpoint) newTLSStreamLocked(l *tlsFactory, peer netip.AddrPort, direction StreamDirection, secure *tlsTransportState) *transportState {
	options := l.options
	options.StateHandler = nil
	state := &transportState{
		endpoint: e, info: l.kind.Info(), published: l.listener.PublishedAddr(), handler: l.options.StateHandler,
		stream: &streamState{
			tls: secure, options: options, parser: e.parser,
			StreamLifecycle: transport.NewStreamLifecycle(peer, direction), terminalDone: make(chan struct{}),
		},
	}
	e.publishTransportLocked(state)

	return state
}

func (state *transportState) finishTLSDial(connect *tlsConnectWork, result socket.TLSResult) {
	connect.cancel()
	e := state.endpoint
	e.mu.Lock()
	canPublish := result.Stream != nil && result.Err == nil && !e.closing && state.stream.Phase() == StreamConnecting
	if canPublish {
		state.stream.backend = result.Stream
	}
	e.mu.Unlock()

	if !canPublish && result.Stream != nil {
		_ = result.Stream.Close()
		<-result.Stream.Done()
	}
	// The socket manager publishes final diagnostics before reporting result.
	// Signal retirement before calling disconnectStream, which may join it.
	close(connect.done)
	defer state.finishTLSRead(net.ErrClosed, false)
	info := connect.attempt.Info()
	if !canPublish {
		state.disconnectStream(tlsResultError(result))
		e.tls.LogOutcome(info, result)
		return
	}
	state.runEstablishedTLS(result.Stream, info, &result)
}

func (state *transportState) runEstablishedTLS(raw *socket.TLSStream, info socket.TLSInfo, outbound *socket.TLSResult) {
	ready := state.announceStreamConnected(info.Local)
	if outbound != nil {
		state.endpoint.tls.LogOutcome(info, *outbound)
	}
	if !ready {
		return
	}
	err := state.readSIPStream()
	state.finishTLSRead(err, info.Version == tls.VersionTLS13 && raw.ReceivedCloseNotify())
}

func (state *transportState) finishTLSRead(cause error, orderly bool) {
	e := state.endpoint
	e.mu.Lock()
	terminal := state.claimStreamTerminationModeLocked(cause, orderly)
	e.mu.Unlock()
	// A reader can also exit while an idle or graceful close already owns
	// retirement. It must not interrupt that owner's alert.
	if terminal.state != nil {
		terminal.receiving = true
		terminal.run()
	}
}

// TLSInfo returns a detached local negotiation snapshot. A pending attempt
// can have negotiation details before local publication. Established remains
// true for a published stream after disconnection. Use StreamInfo for current
// connection lifetime. The second result is false for a non-TLS transport.
func (t *Transport) TLSInfo() (TLSInfo, bool) {
	if t != nil && t.state != nil && t.state.info.Secure && t.state.stream != nil && t.state.stream.ws != nil {
		return t.state.webSocketTLSInfo(), true
	}
	if t == nil || t.state == nil || t.state.stream == nil || t.state.stream.tls == nil {
		return TLSInfo{}, false
	}
	state := t.state
	e := state.endpoint
	e.mu.Lock()
	secure := state.stream.tls
	established, backend := secure.established, state.stream.backend
	e.mu.Unlock()
	var info socket.TLSInfo
	if secure.connect != nil {
		info = secure.connect.attempt.Info()
	} else if raw, ok := backend.(*socket.TLSStream); ok {
		info = raw.Info()
	}
	info.Established = established
	return transportpolicy.Project(info), true
}
