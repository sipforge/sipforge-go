package transport

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportpolicy"
)

// DialWebSocket connects to the selected socket address and upgrades using
// the original URL authority and resource. It never follows redirects or
// consults proxy settings. The caller owns a successful connection. The
// context governs establishment only and must be bounded by its caller.
func DialWebSocket(ctx context.Context, u *url.URL, peer netip.AddrPort, options WebSocketDialOptions, handshakes *socket.TLSHandshakes) (*WebSocketConn, TLSInfo, error) {
	if err := ValidateWebSocketDial(u, options); err != nil {
		return nil, TLSInfo{}, err
	}
	if ctx == nil || !peer.IsValid() || peer.Addr().IsUnspecified() || peer.Addr().IsMulticast() || peer.Port() == 0 {
		return nil, TLSInfo{}, errors.New("WebSocket acquisition requires a context and unicast peer")
	}
	secure := u.Scheme == "wss"
	peer = netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port())
	network := "tcp4"
	if peer.Addr().Is6() {
		network = "tcp6"
	}
	raw, err := socket.DialTCP(ctx, true, network, peer, netip.AddrPort{})
	if err != nil {
		return nil, TLSInfo{}, &WebSocketUpgradeError{cause: err}
	}
	keep := false
	defer func() {
		if !keep {
			_ = raw.Close()
		}
	}()

	var info TLSInfo
	var conn net.Conn = raw
	if secure {
		policy := options.TLS
		if policy == nil {
			policy, err = NewTLSClientPolicy(TLSClientOptions{ExpectedIdentity: u.Hostname(), ServerName: u.Hostname()})
			if err != nil {
				return nil, TLSInfo{}, err
			}
		}
		tlsConn, snapshot, err := handshakes.NegotiateWebSocketClient(ctx, raw, transportpolicy.Backend((*transportpolicy.Client)(policy)), u.Hostname())
		info = transportpolicy.Project(snapshot)
		if err != nil {
			return nil, info, &WebSocketUpgradeError{TLS: info, cause: err}
		}
		conn = tlsConn
	}

	var claimed atomic.Bool
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		if cause := context.Cause(ctx); cause != nil {
			return nil, cause
		}
		if !claimed.CompareAndSwap(false, true) {
			return nil, errors.New("WebSocket handshake cannot reuse its TCP dial")
		}
		return conn, nil
	}
	backend := &http.Transport{
		DialContext:            dial,
		DialTLSContext:         dial,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: webSocketHeaderBytes,
	}
	defer backend.CloseIdleConnections()
	client := &http.Client{
		Transport: webSocketHTTPClient{transport: backend, raw: raw, frameTimeout: cmp.Or(options.FrameTimeout, 30*time.Second)},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	headers := make(http.Header)
	if options.Origin != "" {
		headers.Set("Origin", options.Origin)
	}
	if options.Authorization != "" {
		headers.Set("Authorization", options.Authorization)
	}
	cookieRequest := http.Request{Header: headers}
	for _, cookie := range options.Cookies {
		cookieRequest.AddCookie(cookie)
	}
	ws, response, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{
		HTTPClient: client, HTTPHeader: headers, Host: u.Host, Subprotocols: []string{webSocketSIPProtocol},
	})
	if err == nil {
		switch {
		case len(response.Header.Values("Sec-WebSocket-Accept")) != 1:
			err = errors.New("WebSocket upgrade response requires exactly one accept key")
		case ws.Subprotocol() != webSocketSIPProtocol || !isWebSocketSelection(response.Header.Values("Sec-WebSocket-Protocol")):
			err = errors.New("SIP WebSocket subprotocol was not selected exactly once")
		}
		if err != nil {
			_ = raw.Close()
			_ = ws.CloseNow()
		}
	}
	if err != nil {
		failure := &WebSocketUpgradeError{TLS: info, cause: err}
		if response != nil {
			failure.Status = response.StatusCode
			if failure.Status == http.StatusUnauthorized {
				failure.Challenges = slices.Clone(response.Header.Values("Www-Authenticate"))
			}
			if response.Body != nil {
				_ = response.Body.Close()
			}
		}
		return nil, info, failure
	}
	if cause := context.Cause(ctx); cause != nil {
		_ = raw.Close()
		_ = ws.CloseNow()
		return nil, info, cause
	}
	keep = true
	return &WebSocketConn{ws: ws, raw: raw}, info, nil
}

func isWebSocketSelection(values []string) bool {
	return len(values) == 1 && strings.Trim(values[0], " \t") == webSocketSIPProtocol
}

type webSocketHTTPClient struct {
	transport    *http.Transport
	raw          *net.TCPConn
	frameTimeout time.Duration
}

func (c webSocketHTTPClient) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := c.transport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		// Only status and headers are exposed to the caller. Discard rather
		// than reading a possibly stalled HTTP error body.
		_ = res.Body.Close()
		res.Body = http.NoBody
		return res, nil
	}
	if stream, ok := res.Body.(io.ReadWriteCloser); ok {
		res.Body = &webSocketUpgradeBody{ReadWriteCloser: stream, reader: webSocketFrameReader{
			input: stream, setDeadline: c.raw.SetReadDeadline, timeout: c.frameTimeout,
		}}
	}
	return res, nil
}
