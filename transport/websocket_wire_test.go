package transport

import (
	"bufio"
	"context"
	"crypto/sha1" //nolint:gosec // RFC 6455 specifies SHA-1 for the upgrade response.
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestWebSocketClientWireFailures(t *testing.T) {
	for _, tc := range []struct {
		name         string
		protocol     string
		wire         []byte
		upgradeError bool
		duplicateKey bool
		waitForRead  bool
		want         error
		wantTimeout  bool
	}{
		{name: "missing protocol", upgradeError: true},
		{name: "wrong case", protocol: "SIP", upgradeError: true},
		{name: "repeated accept key", protocol: "sip", duplicateKey: true, upgradeError: true},
		{name: "repeated protocol", protocol: "sip\r\nSec-WebSocket-Protocol: sip", upgradeError: true},
		{name: "masked server frame", protocol: "sip", wire: []byte{0x82, 0x80}, want: errWebSocketMaskDirection},
		{name: "partial header", protocol: "sip", wire: []byte{0x82}, waitForRead: true, wantTimeout: true},
		{name: "incomplete body", protocol: "sip", wire: []byte{0x82, 0x05, 'h', 'i'}, want: io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			finished := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, rw, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				// The independent peer sends raw 101 headers and frame bytes
				// in one flush to exercise the transport's buffered read path.
				responseKey := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11")) //nolint:gosec // RFC 6455.
				_, _ = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\n", base64.StdEncoding.EncodeToString(responseKey[:]))
				if tc.duplicateKey {
					_, _ = fmt.Fprintf(rw, "Sec-WebSocket-Accept: %s\r\n", base64.StdEncoding.EncodeToString(responseKey[:]))
				}
				if tc.protocol != "" {
					_, _ = fmt.Fprintf(rw, "Sec-WebSocket-Protocol: %s\r\n", tc.protocol)
				}
				_, _ = rw.WriteString("\r\n")
				_, _ = rw.Write(tc.wire)
				if err := rw.Flush(); err != nil {
					t.Error(err)
				}
				if tc.waitForRead {
					<-finished
				}
			}))
			defer server.Close()
			defer close(finished)
			peer := server.Listener.Addr().(*net.TCPAddr).AddrPort()
			u, err := ParseWebSocketURL("ws://" + peer.String())
			if err != nil {
				t.Fatal(err)
			}
			conn, _, err := DialWebSocket(ctx, u, peer, WebSocketDialOptions{FrameTimeout: 75 * time.Millisecond}, nil)
			if tc.upgradeError {
				if err == nil || conn != nil {
					t.Fatal("accepted invalid subprotocol")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_, reader, err := conn.Reader(ctx)
			if err == nil {
				_, err = io.ReadAll(reader)
			}
			if tc.wantTimeout {
				if deadline, ok := errors.AsType[net.Error](err); !ok || !deadline.Timeout() || ctx.Err() != nil {
					t.Fatalf("expected frame deadline well before caller deadline, got %v", err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("read error = %v, want %v", err, tc.want)
			}
		})
	}
}

const rawWebSocketUpgradeRequest = "GET / HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: MDEyMzQ1Njc4OWFiY2RlZg==\r\nSec-WebSocket-Protocol: sip\r\n\r\n"

func TestWebSocketListenerPartialHeaderDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	accepted := make(chan *WebSocketConn, 1)
	server, err := NewWebSocketListener(netip.MustParseAddrPort("127.0.0.1:0"), WebSocketServerOptions{FrameTimeout: 75 * time.Millisecond}, nil, nil, func(conn *WebSocketConn, _ TLSInfo) error {
		accepted <- conn
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.Start()
	var dialer net.Dialer
	raw, err := dialer.DialContext(ctx, "tcp", server.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := io.WriteString(raw, rawWebSocketUpgradeRequest+"\x82"); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(raw), &http.Request{Method: http.MethodGet})
	if err != nil || response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade = %v, err = %v", response, err)
	}
	select {
	case conn := <-accepted:
		defer conn.Close()
		_, _, err := conn.Reader(ctx)
		if deadline, ok := errors.AsType[net.Error](err); !ok || !deadline.Timeout() || ctx.Err() != nil {
			t.Fatalf("expected frame deadline well before caller deadline, got %v", err)
		}
	case <-ctx.Done():
		t.Fatal(context.Cause(ctx))
	}
}

func TestWebSocketAuthorizationObservesPeerCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	began, canceled := make(chan struct{}), make(chan error, 1)
	server, err := NewWebSocketListener(netip.MustParseAddrPort("127.0.0.1:0"), WebSocketServerOptions{Authorize: func(ctx context.Context, _ WebSocketUpgradeRequest) WebSocketAuthorization {
		close(began)
		<-ctx.Done()
		canceled <- context.Cause(ctx)
		return WebSocketAuthorization{}
	}}, nil, nil, func(*WebSocketConn, TLSInfo) error {
		t.Error("published after peer canceled authorization")
		return errors.New("unexpected publication")
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.Start()
	var dialer net.Dialer
	raw, err := dialer.DialContext(ctx, "tcp", server.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := io.WriteString(raw, rawWebSocketUpgradeRequest); err != nil {
		t.Fatal(err)
	}
	select {
	case <-began:
	case <-ctx.Done():
		t.Fatal(context.Cause(ctx))
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("authorization cancellation = %v", err)
		}
	case <-ctx.Done():
		t.Fatal("authorization did not observe peer cancellation")
	}
}

func TestWebSocketAdvertisesSupportedVersion(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	l, err := NewWebSocketListener(netip.MustParseAddrPort("127.0.0.1:0"), WebSocketServerOptions{}, nil, nil, func(*WebSocketConn, TLSInfo) error {
		t.Error("published unsupported WebSocket version")
		return errors.New("unexpected publication")
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Start()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", l.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
	}
	request := strings.Replace(rawWebSocketUpgradeRequest, "Sec-WebSocket-Version: 13", "Sec-WebSocket-Version: 12", 1)
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadRequest || res.Header.Get("Sec-WebSocket-Version") != "13" {
		t.Fatalf("unsupported version response = %d, versions %q", res.StatusCode, res.Header.Values("Sec-WebSocket-Version"))
	}
}
