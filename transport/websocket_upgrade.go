package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// WebSocketUpgradeRequest is the detached input to an HTTP authorization
// callback. Only fields from the bounded upgrade request are supplied.
type WebSocketUpgradeRequest struct {
	Peer          netip.AddrPort
	Resource      string
	Origin        string
	Cookies       []*http.Cookie
	Authorization string
}

// WebSocketAuthorization permits an upgrade with zero Status. Status 401
// requests a WWW-Authenticate challenge. Status 403 refuses access.
type WebSocketAuthorization struct {
	Status     int
	Challenges []string
}

// WebSocketAuthorizeFunc runs before the server upgrades a connection. It
// should return promptly after ctx expires. It may overlap other callbacks
// and must not wait for closure of its listener or endpoint.
type WebSocketAuthorizeFunc func(ctx context.Context, request WebSocketUpgradeRequest) WebSocketAuthorization

func (l *WebSocketListener) upgrade(w http.ResponseWriter, r *http.Request) {
	conn := r.Context().Value(webSocketConnKey{}).(*webSocketListenerConn)
	peer := conn.RemoteAddr().(*net.TCPAddr).AddrPort()
	refuse := func(status int, cause error) {
		http.Error(w, http.StatusText(status), status)
		l.reportFailure(peer, conn.info, &WebSocketUpgradeError{Status: status, TLS: conn.info, cause: cause})
	}
	if status := l.checkUpgrade(w, r); status != 0 {
		refuse(status, nil)
		return
	}
	ctx, cancel := context.WithCancelCause(conn.ctx)
	stopRequest := context.AfterFunc(r.Context(), func() { cancel(context.Cause(r.Context())) })
	defer cancel(nil)
	defer stopRequest()
	if err := context.Cause(ctx); err != nil {
		refuse(http.StatusServiceUnavailable, err)
		return
	}
	if l.options.Authorize != nil {
		decision, err := l.authorize(ctx, WebSocketUpgradeRequest{
			Peer: peer, Resource: r.URL.RequestURI(), Origin: r.Header.Get("Origin"),
			Cookies: r.Cookies(), Authorization: r.Header.Get("Authorization"),
		})
		if err != nil {
			refuse(http.StatusServiceUnavailable, err)
			return
		}
		if decision.Status != 0 {
			for _, challenge := range decision.Challenges {
				w.Header().Add("Www-Authenticate", challenge)
			}
			refuse(decision.Status, nil)
			return
		}
	}
	if cause := context.Cause(ctx); cause != nil {
		refuse(http.StatusServiceUnavailable, cause)
		return
	}
	if !stopRequest() || r.Context().Err() != nil {
		return
	}

	// Having checked Origin and the original token list ourselves, supply
	// only the exact offered token to the library's case-folding selector.
	r.Header.Set("Sec-WebSocket-Protocol", webSocketSIPProtocol)
	ws, err := websocket.Accept(webSocketUpgradeWriter{ResponseWriter: w, frameTimeout: l.options.FrameTimeout}, r, &websocket.AcceptOptions{
		Subprotocols:       []string{webSocketSIPProtocol},
		InsecureSkipVerify: true, // Origin was validated, including scheme and effective port.
	})
	if err != nil {
		l.reportFailure(peer, conn.info, &WebSocketUpgradeError{TLS: conn.info, cause: err})
		return
	}
	defer conn.finish() // HTTP cannot account for this socket after hijacking.
	deadlineStopped := conn.stopDeadline()
	if !deadlineStopped || context.Cause(conn.ctx) != nil || conn.SetDeadline(time.Time{}) != nil || !conn.remove() {
		_ = conn.Close()
		_ = ws.CloseNow()
		return
	}
	upgraded := &WebSocketConn{ws: ws, raw: conn.raw}
	if err := l.accept(upgraded, conn.info); err != nil {
		_ = upgraded.Close()
		l.reportFailure(peer, conn.info, err)
	}
}

type webSocketUpgradeWriter struct {
	http.ResponseWriter
	frameTimeout time.Duration
}

func (w webSocketUpgradeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, buffered, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	// net/http may have read the first WebSocket bytes with the request
	// headers. Fold them into the same validated plaintext stream.
	ahead, err := buffered.Peek(buffered.Reader.Buffered())
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	guarded := &webSocketUpgradedConn{Conn: conn, reader: webSocketFrameReader{
		input: io.MultiReader(bytes.NewReader(ahead), conn), setDeadline: conn.SetReadDeadline,
		timeout: w.frameTimeout, check: webSocketMaskCheck{masked: true},
	}}
	return guarded, bufio.NewReadWriter(bufio.NewReader(guarded), buffered.Writer), nil
}

type webSocketUpgradedConn struct {
	net.Conn
	reader webSocketFrameReader
}

func (c *webSocketUpgradedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func (l *WebSocketListener) checkUpgrade(w http.ResponseWriter, r *http.Request) int {
	if r.Method != http.MethodGet {
		return http.StatusMethodNotAllowed
	}
	if r.ProtoMajor != 1 || r.ProtoMinor != 1 {
		return http.StatusUpgradeRequired
	}
	if r.URL.IsAbs() || r.URL.Host != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 || len(r.Header.Values("Authorization")) > 1 {
		return http.StatusBadRequest
	}
	if r.URL.EscapedPath() != l.options.Path {
		return http.StatusNotFound
	}
	if len(r.Header.Values("Sec-WebSocket-Version")) != 1 || r.Header.Get("Sec-WebSocket-Version") != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		return http.StatusBadRequest
	}
	if !webSocketHeaderToken(r.Header.Values("Connection"), "upgrade") || !webSocketHeaderToken(r.Header.Values("Upgrade"), "websocket") {
		return http.StatusUpgradeRequired
	}
	keys := r.Header.Values("Sec-WebSocket-Key")
	if len(keys) != 1 {
		return http.StatusBadRequest
	}
	key, err := base64.StdEncoding.DecodeString(strings.Trim(keys[0], " \t"))
	if err != nil || len(key) != 16 || !offersSIPProtocol(r.Header.Values("Sec-WebSocket-Protocol")) {
		return http.StatusBadRequest
	}
	if !l.originAllowed(r.Host, r.Header.Values("Origin")) {
		return http.StatusForbidden
	}
	return 0
}

func webSocketHeaderToken(values []string, token string) bool {
	for _, value := range values {
		for part := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.Trim(part, " \t"), token) {
				return true
			}
		}
	}
	return false
}

func offersSIPProtocol(values []string) bool {
	seen := make(map[string]struct{})
	for _, value := range values {
		for part := range strings.SplitSeq(value, ",") {
			token := strings.Trim(part, " \t")
			if !validWebSocketProtocolToken(token) {
				return false
			}
			if _, present := seen[token]; present {
				return false
			}
			seen[token] = struct{}{}
		}
	}
	_, offered := seen[webSocketSIPProtocol]
	return offered
}

func validWebSocketProtocolToken(token string) bool {
	if token == "" {
		return false
	}
	for i := 0; i < len(token); i++ {
		switch b := token[i]; {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", rune(b)):
		default:
			return false
		}
	}
	return true
}

func (l *WebSocketListener) originAllowed(host string, values []string) bool {
	if len(values) == 0 {
		return true
	}
	if len(values) != 1 {
		return false
	}
	origin, ok := webSocketOrigin(values[0])
	if !ok {
		return false
	}
	if _, allowed := l.origins[origin]; allowed {
		return true
	}
	scheme := "http://"
	if l.policy != nil {
		scheme = "https://"
	}
	current, ok := webSocketOrigin(scheme + host)
	return ok && current == origin
}

func (l *WebSocketListener) authorize(ctx context.Context, request WebSocketUpgradeRequest) (WebSocketAuthorization, error) {
	if cause := context.Cause(ctx); cause != nil {
		return WebSocketAuthorization{}, cause
	}
	var release func()
	if l.handshakes != nil {
		var available bool
		release, available = l.handshakes.ReserveWebSocketAuthorization()
		if !available {
			return WebSocketAuthorization{}, ErrUnavailable
		}
	} else {
		select {
		case l.authSlots <- struct{}{}:
			release = func() { <-l.authSlots }
		default:
			return WebSocketAuthorization{}, ErrUnavailable
		}
	}
	result := make(chan WebSocketAuthorization, 1)
	go func() {
		defer release()
		if ctx.Err() == nil {
			result <- l.options.Authorize(ctx, request)
		}
	}()
	select {
	case <-ctx.Done():
		return WebSocketAuthorization{}, context.Cause(ctx)
	case verdict := <-result:
		if cause := context.Cause(ctx); cause != nil {
			return WebSocketAuthorization{}, cause
		}
		return validateWebSocketAuthorization(verdict)
	}
}

func validateWebSocketAuthorization(verdict WebSocketAuthorization) (WebSocketAuthorization, error) {
	if verdict.Status == 0 || verdict.Status == http.StatusForbidden {
		return WebSocketAuthorization{Status: verdict.Status}, nil
	}
	if verdict.Status != http.StatusUnauthorized || len(verdict.Challenges) == 0 {
		return WebSocketAuthorization{}, errors.New("invalid WebSocket authorization result")
	}
	bytes := 0
	for _, challenge := range verdict.Challenges {
		bytes += len(challenge) + len("Www-Authenticate: \r\n")
		if bytes > webSocketHeaderBytes || strings.TrimSpace(challenge) == "" || !validWebSocketHeader(challenge) {
			return WebSocketAuthorization{}, errors.New("invalid WebSocket authentication challenge")
		}
	}
	return verdict, nil
}
