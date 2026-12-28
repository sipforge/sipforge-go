package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
)

func TestWebSocketWirePlainAndSecure(t *testing.T) {
	for _, scheme := range []string{"ws", "wss"} {
		t.Run(scheme, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var handshakes *socket.TLSHandshakes
			var server *TLSServerOptions
			var policy *TLSClientPolicy
			if scheme == "wss" {
				fixture := httptest.NewTLSServer(http.NotFoundHandler())
				t.Cleanup(fixture.Close)
				server = &TLSServerOptions{Certificate: fixture.TLS.Certificates[0]}
				service, err := socket.NewIOService(socket.IOLimits{Registrations: 4, Operations: 4, Bytes: 4096}, false)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = service.Close() })
				handshakes, err = socket.NewTLSHandshakes(service, 2)
				if err != nil {
					t.Fatal(err)
				}
				policy, err = NewTLSClientPolicy(TLSClientOptions{
					ExpectedIdentity: "127.0.0.1", Roots: fixture.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			accepted := make(chan *WebSocketConn, 1)
			listener, err := NewWebSocketListener(netip.MustParseAddrPort("127.0.0.1:0"), WebSocketServerOptions{
				TLS: server, Path: "/sip%2Fline", Authorize: func(_ context.Context, req WebSocketUpgradeRequest) WebSocketAuthorization {
					if req.Resource != "/sip%2Fline?line=2" || len(req.Cookies) != 1 || req.Cookies[0].Name != "session" || req.Cookies[0].Value != "approved" {
						return WebSocketAuthorization{Status: http.StatusUnauthorized, Challenges: []string{`Basic realm="SipForge"`}}
					}
					return WebSocketAuthorization{}
				},
			}, handshakes, nil, func(conn *WebSocketConn, info TLSInfo) error {
				if scheme == "wss" && (!info.Established || info.AttemptID == 0) {
					t.Error("accepted WSS omitted authenticated TLS snapshot")
				}
				accepted <- conn
				return nil
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			listener.Start()
			u, err := ParseWebSocketURL(scheme + "://" + listener.LocalAddr().String() + "/sip%2Fline?line=2")
			if err != nil {
				t.Fatal(err)
			}
			_, info, err := DialWebSocket(ctx, u, listener.LocalAddr(), WebSocketDialOptions{TLS: policy}, handshakes)
			failure, ok := errors.AsType[*WebSocketUpgradeError](err)
			if !ok || failure.Status != http.StatusUnauthorized || !slices.Equal(failure.Challenges, []string{`Basic realm="SipForge"`}) || scheme == "wss" && !info.Established {
				t.Fatalf("challenge = %+v, TLS = %+v, error = %v", failure, info, err)
			}
			client, info, err := DialWebSocket(ctx, u, listener.LocalAddr(), WebSocketDialOptions{TLS: policy, Cookies: []*http.Cookie{{Name: "session", Value: "approved"}}}, handshakes)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if scheme == "wss" && (!info.Established || info.AttemptID == 0 || info.ServerName != "") {
				t.Fatalf("IP TLS identity = %+v", info)
			}
			var peer *WebSocketConn
			select {
			case peer = <-accepted:
			case <-ctx.Done():
				t.Fatal(context.Cause(ctx))
			}
			defer peer.Close()
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			checkWebSocketWireMessage(t, ctx, client, peer, []byte("SIP/2.0 200 OK\r\n\r\n"), false)
			checkWebSocketWireMessage(t, ctx, peer, client, []byte{0xff, 0}, true)
		})
	}
}

func checkWebSocketWireMessage(t *testing.T, ctx context.Context, writer, receiver *WebSocketConn, payload []byte, wantBinary bool) {
	t.Helper()
	result := writer.WriteStream(ctx, payload)
	if result.Count != len(payload) || result.Err != nil {
		t.Fatalf("write = %+v, want %d successful bytes", result, len(payload))
	}
	binary, body, err := receiver.Reader(ctx)
	if err != nil || binary != wantBinary {
		t.Fatalf("reader binary = %v, error = %v", binary, err)
	}
	wire, err := io.ReadAll(body)
	if err != nil || !bytes.Equal(wire, payload) {
		t.Fatalf("payload = %x, error = %v, want %x", wire, err, payload)
	}
}

func TestWebSocketMaskCheck(t *testing.T) {
	// The mask bit in payload and extended-length bytes must not be checked.
	good := append([]byte{0x82, 126, 0, 0x80}, bytes.Repeat([]byte{0x82}, 128)...)
	good = append(good, 0x89, 0, 0x80, 0, 0x82, 127, 0, 0, 0, 0, 0, 0, 0, 0)
	bad := []byte{0x82, 0x80}
	wire := append(bytes.Clone(good), bad...)
	for split := 0; split <= len(wire); split++ {
		var state webSocketMaskCheck
		n, invalid := state.scan(wire[:split])
		if !invalid {
			m, failed := state.scan(wire[split:])
			n, invalid = n+m, failed
		}
		if !invalid || n != len(good)+1 {
			t.Fatalf("split %d accepted %d bytes, invalid = %v", split, n, invalid)
		}
	}
}

func FuzzWebSocketMaskCheck(f *testing.F) {
	f.Add([]byte{0x81, 0, 0x82, 0x80}, uint16(3))
	f.Add([]byte{0x82, 126, 0, 2, 0x80, 0xff, 0x81, 0}, uint16(2))
	f.Fuzz(func(t *testing.T, wire []byte, boundary uint16) {
		var complete, split webSocketMaskCheck
		wantN, wantInvalid := complete.scan(wire)
		i := min(int(boundary), len(wire))
		n, invalid := split.scan(wire[:i])
		if !invalid {
			m, failed := split.scan(wire[i:])
			n, invalid = n+m, failed
		}
		if n != wantN || invalid != wantInvalid || split != complete {
			t.Fatalf("split = %d, %v, %+v, complete = %d, %v, %+v", n, invalid, split, wantN, wantInvalid, complete)
		}
	})
}

func TestWebSocketOptionValidation(t *testing.T) {
	for _, address := range []string{"http://example.test/", "ws:///sip", "wss://user@example.test/", "ws://example.test/#", "ws://example.test:0/", "ws://example.test:65536/", "ws://example.test:/", "ws://[::1]:bad/", "ws://[fe80::1%25en0]/"} {
		if _, err := ParseWebSocketURL(address); err == nil {
			t.Errorf("accepted %q", address)
		}
	}
	for _, path := range []string{"relative", "/sip?team=west", "/sip#west", "/sip%xy", "/sip incoming"} {
		if err := ValidateWebSocketPath(path); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	if !offersSIPProtocol([]string{"other, SIP", "sip"}) || offersSIPProtocol([]string{"SIP"}) || offersSIPProtocol([]string{"sip, sip"}) {
		t.Error("invalid exact subprotocol offer handling")
	}
	if origin, ok := webSocketOrigin("https://EXAMPLE.test:0443"); !ok || origin != "wss://example.test:443" {
		t.Fatalf("normalized origin = %q, valid = %v", origin, ok)
	}
}

func TestWebSocketListenerReleasesStalledHTTPBody(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	released := make(chan struct{}, 2)
	accepted := make(chan *WebSocketConn, 1)
	l, err := NewWebSocketListener(netip.MustParseAddrPort("127.0.0.1:0"), WebSocketServerOptions{
		HandshakeTimeout: 250 * time.Millisecond, MaxPending: 1,
	}, nil, func() (func(), error) {
		return func() { released <- struct{}{} }, nil
	}, func(conn *WebSocketConn, _ TLSInfo) error {
		accepted <- conn
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Start()
	var dialer net.Dialer
	raw, err := dialer.DialContext(ctx, "tcp", l.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := io.WriteString(raw, "GET / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 8192\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-released:
	case <-ctx.Done():
		t.Fatal("an incomplete HTTP body held the handshake slot")
	}
	u, err := ParseWebSocketURL("ws://" + l.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	client, _, err := DialWebSocket(ctx, u, l.LocalAddr(), WebSocketDialOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	select {
	case peer := <-accepted:
		defer peer.Close()
	case <-ctx.Done():
		t.Fatal("valid upgrade did not reuse the listener capacity")
	}
}
