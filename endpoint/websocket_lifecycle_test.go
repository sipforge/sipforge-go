package endpoint

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/transport"
)

func TestWebSocketPeerClaimSerializesAliases(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := &Endpoint{limits: EndpointLimits{TransportRegistrations: 4}}
		peer := netip.MustParseAddrPort("192.0.2.10:443")
		other := netip.MustParseAddrPort("192.0.2.11:443")
		_, releaseFirst, err := e.claimWebSocketPeer(t.Context(), peer, TransportWSS, webSocketKey{authority: "first.example"})
		if err != nil || releaseFirst == nil {
			t.Fatalf("first claim: %v", err)
		}
		_, releaseOther, err := e.claimWebSocketPeer(t.Context(), other, TransportWSS, webSocketKey{authority: "second.example"})
		if err != nil || releaseOther == nil {
			t.Fatalf("independent peer claim: %v", err)
		}
		releaseOther()

		ctx, cancel := context.WithCancel(t.Context())
		waiter := make(chan error, 1)
		go func() {
			_, release, err := e.claimWebSocketPeer(ctx, peer, TransportWSS, webSocketKey{authority: "alias.example", private: true})
			if release != nil {
				release()
			}
			waiter <- err
		}()
		synctest.Wait()
		select {
		case err := <-waiter:
			t.Fatalf("aliased waiter ran before the active claim completed: %v", err)
		default:
		}
		cancel()
		if err := <-waiter; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled waiter: %v", err)
		}
		releaseFirst()

		_, release, err := e.claimWebSocketPeer(t.Context(), peer, TransportWS, webSocketKey{authority: "alias.example"})
		if err != nil || release == nil {
			t.Fatalf("claim after failure or success: %v", err)
		}
		release()
	})
}

func TestWebSocketAcquisitionCancellationReleasesHandshake(t *testing.T) {
	server := newEndpointTest(t, Config{})
	client := newEndpointTest(t, Config{Limits: EndpointLimits{SocketOperations: 1}})
	entered := make(chan struct{}, 1)
	listener, err := server.StartWS(netip.MustParseAddrPort("127.0.0.1:0"), WSListenerOptions{
		Authorize: func(ctx context.Context, req transport.WebSocketUpgradeRequest) transport.WebSocketAuthorization {
			if req.Resource == "/?stall" {
				entered <- struct{}{}
				<-ctx.Done()
			}
			return transport.WebSocketAuthorization{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	attempt, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() {
		conn, err := client.AcquireWebSocket(attempt, "ws://"+listener.LocalAddr().String()+"/?stall", WebSocketAcquireOptions{})
		if conn != nil {
			conn.Release()
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("upgrade never reached authorization")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("acquisition returned %v, want canceled", err)
		}
	case <-ctx.Done():
		t.Fatal("acquisition did not stop after cancellation")
	}

	url := "ws://" + listener.LocalAddr().String() + "/"
	conn, err := client.AcquireWebSocket(ctx, url, WebSocketAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	reused, err := client.AcquireWebSocket(ctx, url, WebSocketAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer reused.Release()
	if conn.state != reused.state {
		t.Fatal("acquisition did not reuse the established connection")
	}
	separate, err := client.AcquireWebSocket(ctx, url, WebSocketAcquireOptions{DisableReuse: true})
	if err != nil {
		t.Fatal(err)
	}
	defer separate.Release()
	if conn.state == separate.state {
		t.Fatal("acquisition reused a connection despite DisableReuse")
	}
}

func TestWebSocketPendingSendsCompleteInAdmissionOrder(t *testing.T) {
	ep := newEndpointTest(t, Config{})
	listener, err := ep.StartWS(netip.MustParseAddrPort("127.0.0.1:0"), WSListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	conn, err := ep.AcquireWebSocket(ctx, "ws://"+listener.LocalAddr().String()+"/", WebSocketAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()

	entered := make(chan struct{})
	unblock := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	first := &streamSend{
		caller: ctx,
		wire:   []byte("OPTIONS sip:service.example SIP/2.0\r\nContent-Length: 0\r\n\r\n"),
		afterRelease: func(TransportSendResult) {
			close(entered)
			<-unblock
		},
	}
	if _, pending, err := conn.startStreamSend(first, nil, listener.LocalAddr()); err != nil || !pending {
		t.Fatalf("first send: pending=%v, %v", pending, err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first completion never ran")
	}

	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	finished := make(chan TransportSendResult, 1)
	second := &streamSend{caller: canceled, wire: first.wire, afterRelease: func(result TransportSendResult) { finished <- result }}
	if _, pending, err := conn.startStreamSend(second, nil, listener.LocalAddr()); err != nil || !pending {
		t.Fatalf("second send: pending=%v, %v", pending, err)
	}
	cancel()
	select {
	case <-second.watchDone:
	case <-ctx.Done():
		t.Fatal("send cancellation was not observed")
	}
	select {
	case got := <-finished:
		t.Fatalf("canceled send completed before preceding callback returned: %+v", got)
	default:
	}
	release()
	select {
	case result := <-finished:
		if result.Count != 0 || !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("canceled send: %+v", result)
		}
	case <-ctx.Done():
		t.Fatal("canceled send failed to complete")
	}
}

func TestWebSocketListenerReleaseAndAdmissionLimits(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	ep := newEndpointTest(t, Config{Limits: EndpointLimits{
		SocketRegistrations: 1, TransportRegistrations: 1,
	}})
	address := netip.MustParseAddrPort("127.0.0.1:0")
	for range 8 {
		listener, err := ep.StartWS(address, WSListenerOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := ep.StartLoopTransport(nil); err != nil {
		t.Fatal(err)
	}
	authorized := make(chan struct{}, 1)
	listener, err := ep.StartWS(address, WSListenerOptions{
		Authorize: func(context.Context, transport.WebSocketUpgradeRequest) transport.WebSocketAuthorization {
			authorized <- struct{}{}
			return transport.WebSocketAuthorization{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	client := newEndpointTest(t, Config{})
	conn, err := client.AcquireWebSocket(ctx, "ws://"+listener.LocalAddr().String()+"/", WebSocketAcquireOptions{})
	if conn != nil {
		conn.Release()
		t.Fatal("server upgraded a connection without capacity to admit it")
	}
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("refused acquisition: %v", err)
	}
	select {
	case <-authorized:
		t.Fatal("server invoked authorization without reserving connection capacity")
	default:
	}
}
