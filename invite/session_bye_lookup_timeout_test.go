package invite_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
)

func TestInitialServerMissingACKBoundsDeferredBYELookup(t *testing.T) {
	t1 := 8 * time.Millisecond
	td := 160 * time.Millisecond
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: t1, T2: 25 * time.Millisecond, TD: td})
	transport, peer := sessionUDP(t, endpoint)
	type lookup struct {
		target   sipforge.RouteTarget
		started  time.Time
		deadline time.Time
	}
	lookups := make(chan lookup, 2)
	canceled := make(chan error, 2)
	if err := endpoint.SetLocationProvider(func(ctx context.Context, target sipforge.RouteTarget, _ func([]sipforge.LocationCandidate, error)) {
		deadline, _ := ctx.Deadline()
		lookups <- lookup{target, time.Now(), deadline}
		context.AfterFunc(ctx, func() { canceled <- context.Cause(ctx) })
	}); err != nil {
		t.Fatal(err)
	}
	states := make(chan invite.StateEvent, 8)
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	address := sessionPeerAddress(peer)
	target := "sip:callee@" + transport.LocalAddr().String()
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireInvite(target, "sip:caller@"+address.String(), address.String(), "UDP", sdpField, []byte(fullDescription)))
	session := sessionServer(t, results)
	start := time.Now()
	sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
	original, success := sessionUDPRead(t, peer)
	if success.StatusCode() != 200 {
		t.Fatalf("first response = %d, want 200", success.StatusCode())
	}
	sessionState(t, states, invite.Null, invite.Connecting)

	requested := sessionEvent(t, lookups)
	if requested.target.Host != address.Addr().String() || requested.target.Port != address.Port() {
		t.Fatalf("BYE looked up %+v, want the caller's Contact %s", requested.target, address)
	}
	if requested.started.Sub(start)+15*time.Millisecond < 64*t1 {
		t.Fatalf("BYE lookup started %v after the success, want at least %v", requested.started.Sub(start), 64*t1)
	}
	if timeout := requested.deadline.Sub(requested.started); timeout <= 0 || timeout > td {
		t.Fatalf("BYE route deadline relative to lookup = %v, want at most %v", timeout, td)
	}
	if err := sessionEvent(t, canceled); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deferred provider canceled with %v, want deadline exceeded", err)
	}
	event := sessionState(t, states, invite.Connecting, invite.Disconnected)
	if event.Cause.Code != 408 || event.Cause.Received || !errors.Is(event.Cause.Err, sipforge.ErrTransactionTimeout) {
		t.Fatalf("terminal cause = %+v, want local 408 transaction timeout", event.Cause)
	}

	// The peer can have queued the successful retransmissions while the test
	// waits for the lookup. Only the original 200 wire image may arrive.
	if err := peer.SetReadDeadline(time.Now().Add(60 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var wire [8192]byte
	for {
		n, _, err := peer.ReadFromUDPAddrPort(wire[:])
		if err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				break
			}
			t.Fatal(err)
		}
		if !bytes.Equal(wire[:n], original) {
			t.Fatalf("unexpected datagram during deferred BYE lookup:\n%s", wire[:n])
		}
	}
	sessionNoEvent(t, lookups)
	sessionNoEvent(t, states)
}
