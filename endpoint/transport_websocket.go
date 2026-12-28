package endpoint

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"

	"github.com/sipforge/sipforge-go/transport"
)

// WebSocketClientOptions configures outgoing WebSocket connections. The
// automatic client path defaults to "/". Stream options apply to both
// automatic and explicit acquisitions.
type WebSocketClientOptions struct {
	Path   string
	Stream transport.StreamOptions
}

// WSListenerOptions configures a dedicated SIP WebSocket listener. Path
// defaults to "/". Origin values outside the listener's HTTP origin must
// be explicitly allowed. Handshake callbacks must return before waiting
// for the listener or endpoint to close.
type WSListenerOptions struct {
	TCPListenerOptions
	Path           string
	AllowedOrigins []string
	Authorize      transport.WebSocketAuthorizeFunc
	AcceptFailed   func(TLSAcceptFailure)
}

// WSSListenerOptions configures a dedicated authenticated SIP WebSocket listener.
type WSSListenerOptions struct {
	WSListenerOptions
	Server TLSServerOptions
}

// WebSocketAcquireOptions configures an explicit WebSocket upgrade.
// Credentials belong to this acquisition and disable automatic reuse.
type WebSocketAcquireOptions struct {
	TLSClientPolicy *TLSClientPolicy
	Origin          string
	Cookies         []*http.Cookie
	Authorization   string
	Published       PublishedAddress
	DisableReuse    bool
}

type webSocketService struct {
	options WebSocketClientOptions
	// Protected by Endpoint.mu.
	listeners        []*transport.WebSocketListener
	connecting       map[netip.AddrPort]chan struct{}
	pending          int
	openingListeners int
	establishing     int
	receives         int
}

func newWebSocketService(options WebSocketClientOptions) (webSocketService, error) {
	options.Path = cmp.Or(options.Path, "/")
	if err := transport.ValidateWebSocketPath(options.Path); err != nil {
		return webSocketService{}, err
	}
	stream, err := options.Stream.Normalize()
	if err != nil {
		return webSocketService{}, err
	}
	options.Stream = stream
	return webSocketService{options: options}, nil
}

// StartWS binds and starts a dedicated SIP WebSocket listener. Port zero requests
// an ephemeral port. Closing the listener leaves established transports live.
func (e *Endpoint) StartWS(local netip.AddrPort, options WSListenerOptions) (*transport.WebSocketListener, error) {
	l, err := e.startWebSocketListener(local, options, nil)
	return l, endpointError("start WS listener", "", err)
}

// StartWSS binds and starts a dedicated TLS SIP WebSocket listener. Port zero
// requests an ephemeral port. Closing it leaves established transports live.
func (e *Endpoint) StartWSS(local netip.AddrPort, options WSSListenerOptions) (*transport.WebSocketListener, error) {
	l, err := e.startWebSocketListener(local, options.WSListenerOptions, &options.Server)
	return l, endpointError("start WSS listener", "", err)
}

func (e *Endpoint) startWebSocketListener(local netip.AddrPort, options WSListenerOptions, server *TLSServerOptions) (*transport.WebSocketListener, error) {
	if err := e.prepareMessage(); err != nil {
		return nil, err
	}
	stream, err := normalizeTCPListenerOptions(options.TCPListenerOptions)
	if err != nil {
		return nil, err
	}
	listenerOptions := transport.WebSocketServerOptions{
		Path: cmp.Or(options.Path, "/"), Published: stream.Published, AllowedOrigins: options.AllowedOrigins,
		Authorize: options.Authorize, HandshakeTimeout: stream.ConnectTimeout, FrameTimeout: stream.FrameTimeout,
		MaxPending: e.limits.SocketOperations, TLS: server,
	}
	var listener *transport.WebSocketListener
	accept := func(conn *transport.WebSocketConn, tlsInfo TLSInfo) error {
		e.mu.Lock()
		defer e.mu.Unlock()
		if listener.Closing() {
			return ErrTransportClosed
		}
		if err := e.checkWebSocketPublicationLocked(); err != nil {
			return err
		}
		kind := webSocketType(conn.PeerAddr(), server != nil)
		e.publishWebSocketLocked(conn, kind, StreamInbound, listener.PublishedAddr(), stream, webSocketKey{}, tlsInfo)
		return nil
	}
	failed := func(peer netip.AddrPort, info TLSInfo, err error) {
		kind := webSocketType(peer, server != nil)
		e.logTransportDiagnosticError(LogDebug, kind, "upgrade", "WebSocket acceptance failed", err)
		if options.AcceptFailed != nil {
			options.AcceptFailed(TLSAcceptFailure{Info: info, Err: err})
		}
	}

	e.mu.Lock()
	e.webSocket.listeners = slices.DeleteFunc(e.webSocket.listeners, webSocketListenerDone)
	if e.closing || len(e.webSocket.listeners)+e.webSocket.openingListeners >= e.limits.SocketRegistrations {
		err := ErrEndpointCapacity
		if e.closing {
			err = ErrEndpointClosed
		}
		e.mu.Unlock()
		return nil, err
	}
	e.streamWork++
	e.webSocket.openingListeners++
	e.mu.Unlock()
	listener, err = transport.NewWebSocketListener(local, listenerOptions, e.tls, func() (func(), error) {
		return e.reserveWebSocketHandshake(true)
	}, accept, failed)
	e.mu.Lock()
	e.webSocket.openingListeners--
	if err != nil {
		e.mu.Unlock()
		e.finishStreamWork()
		return nil, err
	}
	if e.closing {
		e.mu.Unlock()
		_ = listener.Close()
		e.finishStreamWork()
		return nil, ErrEndpointClosed
	}
	e.webSocket.listeners = append(e.webSocket.listeners, listener)
	listener.Start()
	e.mu.Unlock()
	go func() {
		<-listener.Done()
		e.mu.Lock()
		e.webSocket.listeners = slices.DeleteFunc(e.webSocket.listeners, func(l *transport.WebSocketListener) bool { return l == listener })
		e.mu.Unlock()
		e.finishStreamWork()
	}()
	return listener, nil
}

func webSocketListenerDone(l *transport.WebSocketListener) bool {
	select {
	case <-l.Done():
		return true
	default:
		return false
	}
}

func (e *Endpoint) closeWebSocketListeners() error {
	e.mu.Lock()
	listeners := slices.Clone(e.webSocket.listeners)
	e.mu.Unlock()
	var err error
	for _, l := range listeners {
		err = errors.Join(err, l.Close())
	}
	return err
}

func (e *Endpoint) reserveWebSocketHandshake(inbound bool) (func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, ErrEndpointClosed
	}
	if e.webSocket.pending >= e.limits.SocketOperations {
		return nil, ErrEndpointCapacity
	}
	if inbound {
		if err := e.checkTransportCapacityLocked(); err != nil {
			return nil, err
		}
		e.webSocket.establishing++
	}
	e.webSocket.pending++
	e.streamWork++
	return func() {
		e.mu.Lock()
		e.webSocket.pending--
		if inbound {
			e.webSocket.establishing--
		}
		e.mu.Unlock()
		e.finishStreamWork()
	}, nil
}

// A handshake has already reserved a slot in the common transport budget.
func (e *Endpoint) checkWebSocketPublicationLocked() error {
	if e.closing {
		return ErrEndpointClosed
	}
	if e.transports.Len() >= e.limits.TransportRegistrations {
		return ErrEndpointCapacity
	}
	return nil
}

func webSocketType(peer netip.AddrPort, secure bool) TransportType {
	if peer.Addr().Unmap().Is6() {
		if secure {
			return TransportWSS6
		}
		return TransportWS6
	}
	if secure {
		return TransportWSS
	}
	return TransportWS
}

type webSocketKey struct {
	authority   string
	resource    string
	origin      string
	publication PublishedAddress
	policy      *TLSClientPolicy
	private     bool
}

type webSocketStream struct {
	conn        *transport.WebSocketConn
	key         webSocketKey
	tlsInfo     TLSInfo
	frames      []webSocketFrame
	established bool // protected by Endpoint.mu
}

func (s *streamState) matchesWebSocketPolicy(policy *TLSClientPolicy) bool {
	return policy == nil || s.ws != nil && s.Direction() == StreamOutbound && s.ws.key.policy == policy
}

// AcquireWebSocket establishes or reuses a SIP WebSocket connection to an
// absolute ws or wss URL, independently of any local listener. The caller
// releases the returned handle. The context applies to acquisition only.
func (e *Endpoint) AcquireWebSocket(ctx context.Context, rawURL string, options WebSocketAcquireOptions) (*Transport, error) {
	t, err := e.acquireWebSocketURL(ctx, rawURL, options)
	return t, endpointError("acquire WebSocket transport", "", err)
}

func (e *Endpoint) acquireWebSocketURL(ctx context.Context, rawURL string, options WebSocketAcquireOptions) (*Transport, error) {
	if err := e.prepareMessage(); err != nil {
		return nil, err
	}
	u, err := transport.ParseWebSocketURL(rawURL)
	if err != nil {
		return nil, err
	}
	if err := transport.ValidateWebSocketDial(u, options.dialOptions()); err != nil {
		return nil, err
	}
	if ctx == nil || (options.Published.Host != "" && !transport.ValidPublishedHost(options.Published.Host)) {
		return nil, ErrInvalidRoute
	}
	kind := TransportWS
	if u.Scheme == "wss" {
		kind = TransportWSS
	}
	if addr, err := netip.ParseAddr(u.Hostname()); err == nil {
		kind = webSocketType(netip.AddrPortFrom(addr, 0), kind.Info().Secure)
	}
	port := kind.Info().DefaultPort
	if u.Port() != "" {
		number, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || number == 0 {
			return nil, ErrInvalidRoute
		}
		port = uint16(number)
	}
	target := RouteTarget{Host: u.Hostname(), ReferenceHost: u.Hostname(), Port: port, Transport: kind.Info(), RequireSecure: kind.Info().Secure}
	ctx, cancel := context.WithTimeout(ctx, e.webSocket.options.Stream.ConnectTimeout)
	defer cancel()
	type location struct {
		candidates []LocationCandidate
		err        error
	}
	found := make(chan location, 1)
	if err := e.Locate(ctx, target, func(candidates []LocationCandidate, err error) { found <- location{candidates, err} }); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case result := <-found:
		if result.err != nil {
			return nil, result.err
		}
		last := ErrTransportUnavailable
		for _, c := range result.candidates {
			if c.Transport != webSocketType(c.Address, kind.Info().Secure) || c.Address.Port() != port {
				continue
			}
			t, err := e.acquireWebSocketAt(ctx, u, c, options)
			if err == nil {
				return t, nil
			}
			last = err
			// A handshake decision (including authentication and TLS
			// identity) applies to the selected service, not just its IP.
			if failure, ok := errors.AsType[*transport.WebSocketUpgradeError](err); ok &&
				(failure.Status != 0 || failure.TLS.Verification != 0) {
				break
			}
		}
		return nil, last
	}
}

func (options WebSocketAcquireOptions) dialOptions() transport.WebSocketDialOptions {
	return transport.WebSocketDialOptions{TLS: options.TLSClientPolicy, Origin: options.Origin, Cookies: options.Cookies, Authorization: options.Authorization}
}

// AcquireWebSocketCandidate uses a previously resolved SIP WebSocket
// candidate. The original authority identifies the TLS peer. The caller
// releases the returned handle. The context applies to acquisition only.
func (e *Endpoint) AcquireWebSocketCandidate(ctx context.Context, target RouteTarget, candidate LocationCandidate, policy *TLSClientPolicy) (*Transport, error) {
	t, err := e.acquireWebSocketCandidate(ctx, target, candidate, policy)
	return t, endpointError("acquire SIP WebSocket candidate", "", err)
}

func (e *Endpoint) acquireWebSocketCandidate(ctx context.Context, target RouteTarget, candidate LocationCandidate, policy *TLSClientPolicy) (*Transport, error) {
	if err := e.prepareMessage(); err != nil {
		return nil, err
	}
	if ctx == nil || !candidate.Transport.IsWebSocket() {
		return nil, ErrUnsuitableTransport
	}
	info := candidate.Transport.Info()
	preference := target.Transport
	if preference.Type != TransportUnspecified {
		preference = preference.Type.Info()
	}
	protocol := preference.Protocol
	if target.RequiresSecureTransport() && protocol == "WS" {
		protocol = "WSS"
	}
	if protocol != "" && info.Protocol != protocol || target.RequiresSecureTransport() && !info.Secure ||
		preference.Family == AddressFamilyIPv6 && info.Family != AddressFamilyIPv6 {
		return nil, ErrUnsuitableTransport
	}
	host := cmp.Or(target.ReferenceHost, target.Host)
	scheme := "ws"
	if info.Secure {
		scheme = "wss"
	}
	path := e.webSocket.options.Path
	decodedPath, err := url.PathUnescape(path)
	if err != nil {
		return nil, ErrInvalidRoute
	}
	u := &url.URL{
		Scheme: scheme, Host: net.JoinHostPort(host, strconv.FormatUint(uint64(candidate.Address.Port()), 10)),
		Path: decodedPath, RawPath: path,
	}
	validated, err := transport.ParseWebSocketURL(u.String())
	if err != nil {
		return nil, err
	}
	return e.acquireWebSocketAt(ctx, validated, candidate, WebSocketAcquireOptions{TLSClientPolicy: policy})
}

func (e *Endpoint) acquireWebSocketAt(ctx context.Context, u *url.URL, candidate LocationCandidate, options WebSocketAcquireOptions) (*Transport, error) {
	secure := u.Scheme == "wss"
	peer := candidate.Address
	if !validResponsePeer(peer) || peer.Addr().IsMulticast() || candidate.Transport != webSocketType(peer, secure) {
		return nil, ErrUnsuitableTransport
	}
	peer = netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port())
	dial := options.dialOptions()
	if err := transport.ValidateWebSocketDial(u, dial); err != nil {
		return nil, err
	}
	stream := e.webSocket.options.Stream
	dial.FrameTimeout = stream.FrameTimeout
	if options.Published.Host != "" {
		stream.Published.Host = options.Published.Host
	}
	if options.Published.Port != 0 {
		stream.Published.Port = options.Published.Port
	}
	key := webSocketKey{authority: u.Host, resource: u.RequestURI(), origin: options.Origin, publication: stream.Published,
		policy: options.TLSClientPolicy, private: options.DisableReuse || options.Authorization != "" || len(options.Cookies) != 0}
	connected := false
	defer func() {
		if connected {
			e.logTransportLifecycle(LogDebug, candidate.Transport, "connect", "transport connected")
		}
	}()
	release, err := e.reserveWebSocketHandshake(false)
	if err != nil {
		return nil, err
	}
	defer release()
	owner, retire := context.WithCancelCause(ctx)
	defer retire(nil)
	stop := context.AfterFunc(e.statelessContext, func() { retire(ErrEndpointClosed) })
	ctx, cancel := context.WithTimeout(owner, stream.ConnectTimeout)
	defer cancel()
	defer stop()
	t, unlock, err := e.claimWebSocketPeer(ctx, peer, candidate.Transport, key)
	if unlock == nil {
		return t, err
	}
	defer unlock()
	conn, info, err := transport.DialWebSocket(ctx, u, peer, dial, e.tls)
	if err != nil {
		e.logTransportDiagnosticError(LogDebug, candidate.Transport, "upgrade", "WebSocket upgrade failed", err)
		return nil, err
	}
	e.mu.Lock()
	if err = e.checkWebSocketPublicationLocked(); err == nil {
		err = context.Cause(ctx)
	}
	if err != nil {
		e.mu.Unlock()
		_ = conn.Close()
		return nil, err
	}
	state := e.publishWebSocketLocked(conn, candidate.Transport, StreamOutbound, udpPublication(stream.Published, conn.LocalAddr()), tcpOptionsForWebSocket(stream), key, info)
	held := state.retainTransportLocked()
	e.mu.Unlock()
	if held == nil {
		return nil, ErrTransportClosed
	}
	connected = true
	return held, nil
}

func (e *Endpoint) claimWebSocketPeer(ctx context.Context, peer netip.AddrPort, kind TransportType, key webSocketKey) (*Transport, func(), error) {
	for {
		e.mu.Lock()
		if err := context.Cause(ctx); err != nil || e.closing {
			e.mu.Unlock()
			return nil, nil, cmp.Or(err, ErrEndpointClosed)
		}
		if waiting := e.webSocket.connecting[peer]; waiting != nil {
			e.mu.Unlock()
			select {
			case <-waiting:
				continue
			case <-ctx.Done():
				return nil, nil, context.Cause(ctx)
			}
		}
		if !key.private {
			for state := range e.transports.Streams() {
				s := state.stream
				if s.ws != nil && s.Direction() == StreamOutbound && s.Ready() && state.registration.Valid() &&
					state.tcpEligibleLocked(kind, peer) && s.ws.key == key {
					held := state.retainTransportLocked()
					e.mu.Unlock()
					return held, nil, nil
				}
			}
		}
		if err := e.checkTransportCapacityLocked(); err != nil {
			e.mu.Unlock()
			return nil, nil, err
		}
		if e.webSocket.connecting == nil {
			e.webSocket.connecting = make(map[netip.AddrPort]chan struct{})
		}
		done := make(chan struct{})
		e.webSocket.connecting[peer] = done
		e.webSocket.establishing++
		e.mu.Unlock()
		return nil, func() {
			e.mu.Lock()
			delete(e.webSocket.connecting, peer)
			e.webSocket.establishing--
			close(done)
			e.mu.Unlock()
		}, nil
	}
}

func tcpOptionsForWebSocket(options transport.StreamOptions) TCPListenerOptions {
	return TCPListenerOptions{
		Published: options.Published, ConnectTimeout: options.ConnectTimeout, InitialIdleTimeout: options.InitialIdleTimeout,
		IdleTimeout: options.IdleTimeout, FrameTimeout: options.FrameTimeout, WriteTimeout: options.WriteTimeout, Framing: options.Framing,
	}
}
