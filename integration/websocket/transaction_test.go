package websocket_test

import (
	"bytes"
	"context"
	"net/netip"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/endpoint"
	"github.com/sipforge/sipforge-go/sip"
)

func TestWebSocketInviteFailureACKKeepsOriginalConnection(t *testing.T) {
	server := newEndpoint(t, sipforge.Config{EnableTransactions: true})
	client := newEndpoint(t, sipforge.Config{EnableTransactions: true})
	listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan receivedRequest, 4)
	register(t, server, sipforge.Module{Name: "new-invite", ReceiveRequest: captureRequest(t, requests)})
	ctx, cancel := context.WithTimeout(t.Context(), 2*wait)
	defer cancel()
	conn, err := client.AcquireWebSocket(ctx, "ws://"+listener.LocalAddr().String()+"/", endpoint.WebSocketAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()

	const uri = "sip:callee@callee.invalid;transport=ws"
	out := newRequest(t, client, uri, "INVITE")
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	statuses := make(chan int, 2)
	clientTx, err := client.NewInviteClientTransaction(out, func(_ *sipforge.Transaction, event sipforge.TransactionEvent) {
		if event.Kind == sipforge.TransactionReceive {
			publish(t, statuses, event.StatusCode)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer clientTx.Release()
	result, _, err := clientTx.SendInvite(ctx, out, conn, netip.AddrPort{}, sipforge.InviteClientOptions{})
	if err != nil || result.Err != nil {
		t.Fatalf("send INVITE = %+v, %v", result, err)
	}

	invite := await(t, requests, "INVITE on server")
	if invite.context != nil {
		defer invite.context.Release()
	}
	if invite.frame != nil {
		defer invite.frame.Release()
	}
	if invite.err != nil || invite.context == nil || invite.frame == nil {
		t.Fatalf("retain INVITE: %v", invite.err)
	}
	if !bytes.HasPrefix(invite.frame.FrameBytes(), []byte("INVITE "+uri+" SIP/2.0\r\n")) {
		t.Fatalf("INVITE wire = %q", invite.frame.FrameBytes())
	}

	type ackInfo struct {
		wire []byte
		peer netip.AddrPort
	}
	acks := make(chan ackInfo, 2)
	serverTx, err := server.NewInviteServerTransaction(invite.context, sipforge.InviteServerOptions{EarlyResponseGuaranteed: true}, func(_ *sipforge.Transaction, event sipforge.TransactionEvent) {
		in := event.Receive
		if in != nil && in.Message().Method().Kind() == sip.MethodAck {
			peer, _ := in.Peer()
			publish(t, acks, ackInfo{bytes.Clone(in.FrameBytes()), peer})
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer serverTx.Release()
	if err := serverTx.FeedRequest(invite.context); err != nil {
		t.Fatal(err)
	}
	busy, err := server.NewResponse(invite.context, 486, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if busy.Message() != nil {
			busy.Release()
		}
	}()
	if result, _, err := serverTx.SendInviteResponse(ctx, busy); err != nil || result.Err != nil {
		t.Fatalf("send INVITE failure = %+v, %v", result, err)
	}
	if code := await(t, statuses, "matching INVITE failure"); code != 486 {
		t.Fatalf("status = %d, want 486", code)
	}
	got := await(t, acks, "transaction ACK on server")
	wantPeer, _ := invite.context.Peer()
	if got.peer != wantPeer || !bytes.HasPrefix(got.wire, []byte("ACK "+uri+" SIP/2.0\r\n")) {
		t.Fatalf("ACK from %s = %q, want original peer %s and request URI", got.peer, got.wire, wantPeer)
	}
}
