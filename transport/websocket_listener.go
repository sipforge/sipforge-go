package transport

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportpolicy"
)

// WebSocketListener owns a dedicated HTTP/1.1 listener and its pending
// upgrades. Successfully adopted connections have independent lifetimes.
type WebSocketListener struct {
	raw        *net.TCPListener
	local      netip.AddrPort
	published  PublishedAddress
	options    WebSocketServerOptions
	origins    map[string]struct{}
	policy     *socket.TLSServerPolicy
	handshakes *socket.TLSHandshakes
	authSlots  chan struct{}
	admit      func() (func(), error)
	accept     func(*WebSocketConn, TLSInfo) error
	failed     func(netip.AddrPort, TLSInfo, error)
	server     *http.Server
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	wg         sync.WaitGroup
	mu         sync.Mutex
	started    bool
	closing    bool
	pending    map[*webSocketListenerConn]struct{}
}

// NewWebSocketListener binds the selected address but does not serve until
// Start. Accept transfers a successful connection when it returns nil.
// Admit optionally reserves endpoint capacity and returns its release. The
// listener calls failed for rejected upgrades. These callbacks can run
// concurrently and must return before waiting for listener or endpoint close.
func NewWebSocketListener(local netip.AddrPort, options WebSocketServerOptions, handshakes *socket.TLSHandshakes, admit func() (func(), error), accept func(*WebSocketConn, TLSInfo) error, failed func(netip.AddrPort, TLSInfo, error)) (*WebSocketListener, error) {
	if !local.IsValid() || accept == nil || options.HandshakeTimeout < 0 || options.FrameTimeout < 0 || options.MaxPending < 0 || (options.TLS != nil && handshakes == nil) {
		return nil, errors.New("invalid WebSocket listener configuration")
	}
	if err := ValidateWebSocketPath(options.Path); err != nil {
		return nil, err
	}
	if options.Published.Host != "" && !ValidPublishedHost(options.Published.Host) {
		return nil, errors.New("invalid WebSocket published host")
	}
	origins := make(map[string]struct{}, len(options.AllowedOrigins))
	for _, raw := range options.AllowedOrigins {
		origin, ok := webSocketOrigin(raw)
		if !ok {
			return nil, errors.New("invalid allowed WebSocket origin")
		}
		origins[origin] = struct{}{}
	}
	policy, err := webSocketServerPolicy(options.TLS)
	if err != nil {
		return nil, err
	}
	if options.Path == "" {
		options.Path = "/"
	}
	if options.HandshakeTimeout == 0 {
		options.HandshakeTimeout = 10 * time.Second
	}
	if options.FrameTimeout == 0 {
		options.FrameTimeout = 30 * time.Second
	}
	if options.MaxPending == 0 {
		options.MaxPending = 16
	}
	local = netip.AddrPortFrom(local.Addr().Unmap(), local.Port())
	network := "tcp4"
	if local.Addr().Is6() {
		network = "tcp6"
	}
	raw, err := socket.ListenTCP(true, network, local)
	if err != nil {
		return nil, err
	}
	bound := raw.Addr().(*net.TCPAddr).AddrPort()
	ctx, cancel := context.WithCancel(context.Background())
	// The listener keeps only the immutable policy and normalized origin set.
	options.AllowedOrigins, options.TLS = nil, nil
	l := &WebSocketListener{
		raw: raw, local: bound, published: options.Published.WithBoundDefaults(bound), options: options,
		origins: origins, policy: policy, handshakes: handshakes, authSlots: make(chan struct{}, options.MaxPending),
		admit: admit, accept: accept, failed: failed, ctx: ctx, cancel: cancel, done: make(chan struct{}),
		pending: make(map[*webSocketListenerConn]struct{}),
	}
	l.server = &http.Server{
		Handler: http.HandlerFunc(l.upgrade), BaseContext: func(net.Listener) context.Context { return ctx },
		MaxHeaderBytes: webSocketHeaderBytes, ReadHeaderTimeout: options.HandshakeTimeout, ReadTimeout: options.HandshakeTimeout,
		WriteTimeout: options.HandshakeTimeout, ErrorLog: log.New(io.Discard, "", 0),
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			return context.WithValue(ctx, webSocketConnKey{}, conn.(*webSocketListenerConn))
		},
		ConnState: func(conn net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				conn.(*webSocketListenerConn).finish()
			}
		},
	}
	l.server.SetKeepAlivesEnabled(false)
	return l, nil
}

// Start begins processing connection attempts after the listener has been
// registered. Repeated calls leave a running listener unchanged.
func (l *WebSocketListener) Start() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closing || l.started {
		return
	}
	l.started = true
	go func() {
		_ = l.server.Serve(webSocketTCPListener{l})
		l.stop()
		l.wg.Wait()
		close(l.done)
	}()
}

// LocalAddr returns the actual listener bind endpoint.
func (l *WebSocketListener) LocalAddr() netip.AddrPort { return l.local }

// PublishedAddr returns the SIP publication associated with accepted flows.
func (l *WebSocketListener) PublishedAddr() PublishedAddress { return l.published }

// Closing reports whether the listener has stopped admitting upgrades.
func (l *WebSocketListener) Closing() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closing
}

// Done closes after serving and pending upgrade work have finished.
func (l *WebSocketListener) Done() <-chan struct{} { return l.done }

// Close stops acceptance and closes pending sockets, then waits for their
// retirement. Accepted connections retain their independent lifetimes.
func (l *WebSocketListener) Close() error {
	l.stop()
	<-l.done
	return nil
}

func (l *WebSocketListener) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closing {
		return
	}
	l.closing = true
	l.cancel()
	_ = l.raw.Close()
	for child := range l.pending {
		_ = child.raw.Close()
	}
	if !l.started {
		close(l.done)
	}
}

type webSocketTCPListener struct{ parent *WebSocketListener }

func (l webSocketTCPListener) Addr() net.Addr { return l.parent.raw.Addr() }
func (l webSocketTCPListener) Close() error   { return l.parent.raw.Close() }

func (l webSocketTCPListener) Accept() (net.Conn, error) {
	for {
		raw, err := l.parent.raw.AcceptTCP()
		if err != nil {
			return nil, err
		}
		conn, err := l.parent.track(raw)
		if err == nil {
			return conn, nil
		}
		_ = raw.Close()
	}
}

func (l *WebSocketListener) track(raw *net.TCPConn) (*webSocketListenerConn, error) {
	var release func()
	if l.admit != nil {
		var err error
		release, err = l.admit()
		if err != nil {
			return nil, err
		}
	}
	l.mu.Lock()
	if l.closing || len(l.pending) >= l.options.MaxPending {
		l.mu.Unlock()
		if release != nil {
			release()
		}
		return nil, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(l.ctx, l.options.HandshakeTimeout)
	conn := &webSocketListenerConn{raw: raw, owner: l, ctx: ctx, cancel: cancel, release: release}
	if deadline, ok := ctx.Deadline(); ok {
		if err := raw.SetDeadline(deadline); err != nil {
			l.mu.Unlock()
			cancel()
			if release != nil {
				release()
			}
			return nil, err
		}
	}
	// net/http adjusts deadlines during request parsing and hijacking. The
	// accepted socket retains one upper bound across TLS, headers and auth.
	conn.stopDeadline = context.AfterFunc(ctx, func() { _ = raw.Close() })
	l.pending[conn] = struct{}{}
	l.wg.Add(1)
	l.mu.Unlock()
	return conn, nil
}

type webSocketConnKey struct{}

type webSocketListenerConn struct {
	raw          *net.TCPConn
	owner        *WebSocketListener
	ctx          context.Context
	cancel       context.CancelFunc
	stopDeadline func() bool
	release      func()
	detach       sync.Once
	once         sync.Once
	verified     sync.Once
	tls          net.Conn
	info         TLSInfo
	verify       error
}

func (c *webSocketListenerConn) finish() {
	c.once.Do(func() {
		c.remove()
		c.stopDeadline()
		c.cancel()
		if c.release != nil {
			c.release()
		}
		c.owner.wg.Done()
	})
}

func (c *webSocketListenerConn) remove() bool {
	removed := false
	c.detach.Do(func() {
		c.owner.mu.Lock()
		delete(c.owner.pending, c)
		removed = !c.owner.closing
		c.owner.mu.Unlock()
	})
	return removed
}

func (c *webSocketListenerConn) verifyTLS() error {
	c.verified.Do(func() {
		tls, snapshot, err := c.owner.handshakes.NegotiateWebSocketServer(c.ctx, c.raw, c.owner.policy)
		c.tls = tls
		c.info = transportpolicy.Project(snapshot)
		c.verify = err
		if err != nil {
			c.owner.reportFailure(c.RemoteAddr().(*net.TCPAddr).AddrPort(), c.info, &WebSocketUpgradeError{TLS: c.info, cause: err})
		}
	})
	return c.verify
}

func (c *webSocketListenerConn) LocalAddr() net.Addr                { return c.raw.LocalAddr() }
func (c *webSocketListenerConn) RemoteAddr() net.Addr               { return c.raw.RemoteAddr() }
func (c *webSocketListenerConn) Close() error                       { return c.raw.Close() }
func (c *webSocketListenerConn) SetDeadline(t time.Time) error      { return c.raw.SetDeadline(t) }
func (c *webSocketListenerConn) SetReadDeadline(t time.Time) error  { return c.raw.SetReadDeadline(t) }
func (c *webSocketListenerConn) SetWriteDeadline(t time.Time) error { return c.raw.SetWriteDeadline(t) }

func (c *webSocketListenerConn) Read(p []byte) (int, error) {
	var conn net.Conn = c.raw
	if c.owner.policy != nil {
		if err := c.verifyTLS(); err != nil {
			return 0, err
		}
		conn = c.tls
	}
	return conn.Read(p)
}

func (c *webSocketListenerConn) Write(p []byte) (int, error) {
	if c.owner.policy == nil {
		return c.raw.Write(p)
	}
	if err := c.verifyTLS(); err != nil {
		return 0, err
	}
	return c.tls.Write(p)
}

func (l *WebSocketListener) reportFailure(peer netip.AddrPort, info TLSInfo, err error) {
	if l.failed != nil && !l.Closing() {
		l.failed(peer, info, err)
	}
}
