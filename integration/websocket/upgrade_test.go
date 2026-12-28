package websocket_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/endpoint"
	"github.com/sipforge/sipforge-go/transport"
)

func TestWebSocketHTTPAuthenticationAndEscapedResource(t *testing.T) {
	server := newEndpoint(t, sipforge.Config{})
	client := newEndpoint(t, sipforge.Config{})
	const (
		path      = "/sip%2Fteam"
		resource  = path + "?line=2"
		realm     = `Basic realm="local-test"`
		authority = "Basic bG9jYWw6dGVzdA=="
	)
	requests := make(chan transport.WebSocketUpgradeRequest, 4)
	listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{
		Path: path,
		Authorize: func(_ context.Context, data transport.WebSocketUpgradeRequest) transport.WebSocketAuthorization {
			publish(t, requests, data)
			if data.Authorization != authority || len(data.Cookies) != 1 || data.Cookies[0].Name != "session" || data.Cookies[0].Value != "test" {
				return transport.WebSocketAuthorization{Status: http.StatusUnauthorized, Challenges: []string{realm}}
			}
			return transport.WebSocketAuthorization{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	url := "ws://" + listener.LocalAddr().String() + resource
	conn, err := client.AcquireWebSocket(ctx, url, endpoint.WebSocketAcquireOptions{})
	if conn != nil {
		conn.Release()
		t.Fatal("server published an unauthenticated connection")
	}
	upgradeErr, ok := errors.AsType[*transport.WebSocketUpgradeError](err)
	if !ok || upgradeErr.Status != http.StatusUnauthorized || len(upgradeErr.Challenges) != 1 || upgradeErr.Challenges[0] != realm {
		t.Fatalf("authentication challenge = %+v, %v", upgradeErr, err)
	}
	if data := await(t, requests, "unauthenticated upgrade"); data.Resource != resource || data.Authorization != "" || len(data.Cookies) != 0 {
		t.Fatalf("unexpected unauthenticated upgrade fields: %+v", data)
	}

	authorized := endpoint.WebSocketAcquireOptions{
		Authorization: authority,
		Cookies:       []*http.Cookie{{Name: "session", Value: "test"}},
	}
	first, err := client.AcquireWebSocket(ctx, url, authorized)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	if data := await(t, requests, "authorized retry"); data.Resource != resource || data.Authorization != authority || len(data.Cookies) != 1 {
		t.Fatalf("retry upgrade fields = %+v", data)
	}
	second, err := client.AcquireWebSocket(ctx, url, authorized)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
	_ = await(t, requests, "independent upgrade involving credentials")
	if first.LocalAddr() == second.LocalAddr() {
		t.Fatal("credential-bearing acquisition automatically reused the first connection")
	}
}

func TestWebSocketClientRejectsRedirect(t *testing.T) {
	client := newEndpoint(t, sipforge.Config{})
	var attempts atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer peer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	conn, err := client.AcquireWebSocket(ctx, "ws"+peer.URL[len("http"):]+"/", endpoint.WebSocketAcquireOptions{})
	if conn != nil {
		conn.Release()
		t.Fatal("redirect produced a connected transport")
	}
	failure, ok := errors.AsType[*transport.WebSocketUpgradeError](err)
	if !ok || failure.Status != http.StatusTemporaryRedirect || attempts.Load() != 1 {
		t.Fatalf("redirect outcome = %v, attempts = %d", err, attempts.Load())
	}
}

func TestWebSocketListenerCancelsPendingAuthorization(t *testing.T) {
	server := newEndpoint(t, sipforge.Config{})
	client := newEndpoint(t, sipforge.Config{})
	hook := make(chan context.Context, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	var connected atomic.Int32
	listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{
		TCPListenerOptions: sipforge.TCPListenerOptions{StateHandler: func(_ *sipforge.Transport, event sipforge.TransportStateEvent) {
			if event == sipforge.TransportStateConnected {
				connected.Add(1)
			}
		}},
		Authorize: func(ctx context.Context, _ transport.WebSocketUpgradeRequest) transport.WebSocketAuthorization {
			publish(t, hook, ctx)
			<-release
			return transport.WebSocketAuthorization{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		conn, err := client.AcquireWebSocket(ctx, "ws://"+listener.LocalAddr().String()+"/", endpoint.WebSocketAcquireOptions{})
		if conn != nil {
			conn.Release()
		}
		result <- err
	}()
	authCtx := await(t, hook, "server authorization callback")
	closed := make(chan error, 1)
	go func() { closed <- listener.Close() }()
	_ = await(t, authCtx.Done(), "authorization attempt cancellation")
	if err := await(t, result, "client upgrade failure"); err == nil {
		t.Fatal("client upgrade succeeded after listener close")
	}
	unblock()
	if err := await(t, closed, "listener shutdown"); err != nil {
		t.Fatal(err)
	}
	if connected.Load() != 0 {
		t.Fatal("late authorization published a connection")
	}
}

func TestWebSocketSerializesEstablishmentAcrossNames(t *testing.T) {
	server := newEndpoint(t, sipforge.Config{})
	client := newEndpoint(t, sipforge.Config{})
	firstEntered := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	var firstReleased, duplicateActive atomic.Bool
	listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{
		Authorize: func(_ context.Context, data transport.WebSocketUpgradeRequest) transport.WebSocketAuthorization {
			switch data.Resource {
			case "/?block":
				close(firstEntered)
				<-release
				firstReleased.Store(true)
				return transport.WebSocketAuthorization{Status: http.StatusForbidden}
			case "/?wait":
				if !firstReleased.Load() {
					duplicateActive.Store(true)
				}
			case "/?cancel":
				t.Error("canceled waiter reached server authorization")
			}
			return transport.WebSocketAuthorization{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	unrelated, err := server.StartWS(loopback, endpoint.WSListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	locations := make(chan string, 4)
	if err := client.SetLocationProvider(func(_ context.Context, target sipforge.RouteTarget, done func([]sipforge.LocationCandidate, error)) {
		address := listener.LocalAddr()
		if target.Host == "unrelated.example.test" {
			address = unrelated.LocalAddr()
		}
		done([]sipforge.LocationCandidate{{Address: address, Transport: transport.WS}}, nil)
		publish(t, locations, target.Host)
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	type acquisition struct {
		conn *sipforge.Transport
		err  error
	}
	acquire := func(ctx context.Context, host string, port uint16, query string) acquisition {
		url := "ws://" + host + ":" + strconv.Itoa(int(port)) + "/?" + query
		conn, err := client.AcquireWebSocket(ctx, url, endpoint.WebSocketAcquireOptions{DisableReuse: true})
		return acquisition{conn, err}
	}
	requireLocated := func(host string) {
		t.Helper()
		if got := await(t, locations, "location of "+host); got != host {
			t.Fatalf("located %q, want %q", got, host)
		}
	}
	const first, second, canceled, other = "first.example.test", "second.example.test", "cancel.example.test", "unrelated.example.test"
	outputs := make(chan acquisition, 1)
	go func() { outputs <- acquire(ctx, first, listener.LocalAddr().Port(), "block") }()
	requireLocated(first)
	_ = await(t, firstEntered, "first authorization callback")
	waiter := make(chan acquisition, 1)
	go func() { waiter <- acquire(ctx, second, listener.LocalAddr().Port(), "wait") }()
	requireLocated(second)

	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	waitCanceled := make(chan acquisition, 1)
	go func() { waitCanceled <- acquire(waitCtx, canceled, listener.LocalAddr().Port(), "cancel") }()
	requireLocated(canceled)
	cancelWait()
	if got := await(t, waitCanceled, "canceled acquisition"); !errors.Is(got.err, context.Canceled) || got.conn != nil {
		if got.conn != nil {
			got.conn.Release()
		}
		t.Fatalf("canceled attempt = %+v", got)
	}

	got := acquire(ctx, other, unrelated.LocalAddr().Port(), "other")
	if got.err != nil || got.conn == nil {
		t.Fatalf("acquisition at a different peer was blocked: %v", got.err)
	}
	defer got.conn.Release()
	requireLocated(other)
	unblock()

	if got := await(t, outputs, "original failed upgrade"); got.err == nil || got.conn != nil {
		if got.conn != nil {
			got.conn.Release()
		}
		t.Fatalf("original acquisition = %+v, want error from authorizer", got)
	}
	after := await(t, waiter, "second acquisition after first slot release")
	if after.err != nil || after.conn == nil {
		t.Fatalf("second acquisition = %+v", after)
	}
	defer after.conn.Release()
	if duplicateActive.Load() {
		t.Fatal("two handshakes overlapped for aliases at the same socket address")
	}
}
