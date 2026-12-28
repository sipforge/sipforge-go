package transport

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/sipforge/sipforge-go/internal/socket"
)

const (
	webSocketSIPProtocol = "sip"
	webSocketHeaderBytes = 16 << 10
)

// WebSocketConn is an upgraded SIP connection. Its owner serializes data
// reads and writes independently and must close it on retirement.
type WebSocketConn struct {
	ws  *websocket.Conn
	raw *net.TCPConn
}

// LocalAddr returns the actual local socket address.
func (c *WebSocketConn) LocalAddr() netip.AddrPort {
	return c.raw.LocalAddr().(*net.TCPAddr).AddrPort()
}

// PeerAddr returns the actual remote socket address.
func (c *WebSocketConn) PeerAddr() netip.AddrPort {
	return c.raw.RemoteAddr().(*net.TCPAddr).AddrPort()
}

// SetReadLimit sets the maximum assembled message size before reads begin.
func (c *WebSocketConn) SetReadLimit(n int64) { c.ws.SetReadLimit(n) }

// Reader returns one message reader and whether it is binary. Consume it
// before calling Reader again. Control frames are handled while reading.
// A read deadline or cancellation may retire the connection.
func (c *WebSocketConn) Reader(ctx context.Context) (binary bool, body io.Reader, err error) {
	kind, body, err := c.ws.Reader(ctx)
	if err != nil {
		return false, nil, safeWebSocketIO(ctx, err)
	}
	return kind == websocket.MessageBinary, webSocketMessageReader{reader: body, ctx: ctx}, nil
}

type webSocketMessageReader struct {
	reader io.Reader
	ctx    context.Context
}

func (r webSocketMessageReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if errors.Is(err, io.EOF) {
		return n, io.EOF
	}
	return n, safeWebSocketIO(r.ctx, err)
}

// WriteStream sends exactly one SIP payload. The count excludes frame bytes
// and is zero on failure because peer receipt of a partial write is unknown.
func (c *WebSocketConn) WriteStream(ctx context.Context, payload []byte) socket.IOResult {
	kind := websocket.MessageBinary
	if utf8.Valid(payload) {
		kind = websocket.MessageText
	}
	if err := c.ws.Write(ctx, kind, payload); err != nil {
		return socket.IOResult{Err: safeWebSocketIO(ctx, err)}
	}
	return socket.IOResult{Count: len(payload)}
}

// Close interrupts all connection I/O without waiting for a peer reply.
func (c *WebSocketConn) Close() error {
	// Close the socket first. The dependency's CloseNow can otherwise wait
	// behind a graceful close handshake that has already claimed retirement.
	err := c.raw.Close()
	_ = c.ws.CloseNow()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// CloseGracefully sends a normal WebSocket close and waits for a peer reply
// within ctx and the backend's bounded close deadline.
func (c *WebSocketConn) CloseGracefully(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { _ = c.raw.Close() })
	defer stop()
	return safeWebSocketIO(ctx, c.ws.Close(websocket.StatusNormalClosure, ""))
}

// WebSocketPeerClosed reports a normal WebSocket closing handshake or a peer
// going away. It inspects only errors returned directly from WebSocket I/O
// to avoid invoking application error methods under an endpoint lock.
func WebSocketPeerClosed(err error) bool {
	closed, ok := err.(websocket.CloseError) //nolint:errorlint // Only an exact, sanitized backend result qualifies.
	if !ok {
		return false
	}
	switch closed.Code {
	case websocket.StatusNormalClosure, websocket.StatusGoingAway, websocket.StatusNoStatusRcvd:
		return true
	default:
		return false
	}
}

// webSocketError suppresses peer-provided text while preserving error
// matching for context, deadlines and caller inspection.
type webSocketError struct {
	message string
	cause   error
}

func (e *webSocketError) Error() string { return e.message }
func (e *webSocketError) Unwrap() error { return e.cause }

func safeWebSocketIO(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if status := websocket.CloseStatus(err); status != -1 {
		return websocket.CloseError{Code: status}
	}
	return &webSocketError{message: "WebSocket I/O failed", cause: err}
}
