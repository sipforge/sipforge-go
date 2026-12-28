package invite_test

import (
	"context"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSessionForkFirstACKSurvivesInviteRetirement(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	const lateHost = "late-fork.example.test"
	lateContact := "sip:abandoned@" + lateHost + ":" + strconv.Itoa(int(sessionPeerAddress(peer).Port()))
	type route struct {
		ctx      context.Context
		complete func()
	}
	locating := make(chan route, 1)
	var delayed atomic.Bool
	candidate := sipforge.LocationCandidate{Address: sessionPeerAddress(peer), Transport: sipforge.TransportUDP}
	err := endpoint.SetLocationProvider(func(ctx context.Context, target sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		finish := func() { complete([]sipforge.LocationCandidate{candidate}, nil) }
		if target.Host == lateHost && !delayed.Swap(true) {
			locating <- route{ctx, finish}
			return
		}
		finish()
	})
	if err != nil {
		t.Fatal(err)
	}
	states := make(chan invite.StateEvent, 16)
	originals := make(chan *sipforge.Transaction, 1)
	session, _, primaryContact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.Kind == sipforge.TransactionTransmit && event.State == sipforge.TransactionCalling {
				originals <- tx.Retain()
			}
		},
	})
	initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
	tx := sessionEvent(t, originals)
	defer tx.Release()
	sessionState(t, states, invite.Null, invite.Calling)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 200, "OK", "selected", primaryContact, sessionAnswer))
	sessionState(t, states, invite.Calling, invite.Connecting)
	_, primaryACK := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, primaryACK, initial, "selected")
	sessionState(t, states, invite.Connecting, invite.Confirmed)

	late := sessionResponse(initial, 200, "OK", "abandoned", lateContact, sessionAnswer)
	sessionUDPWrite(t, peer, transport.LocalAddr(), late)
	pending := sessionEvent(t, locating)
	// Synchronous retirement joins the INVITE's owner callbacks before
	// completing the location held by the already prepared ACK.
	if err := tx.Terminate(200); err != nil || tx.Info().State != sipforge.TransactionDestroyed {
		t.Fatalf("retire initial INVITE: state %v, %v", tx.Info().State, err)
	}
	if err := pending.ctx.Err(); err != nil {
		t.Fatalf("retiring the INVITE canceled the pending fork ACK route: %v", err)
	}
	pending.complete()
	ackWire, lateACK := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, lateACK, initial, "abandoned")
	sessionAssertMethodTarget(t, ackWire, "ACK", lateContact)
	byeWire, bye := sessionUDPRequest(t, peer, sip.MethodBye)
	sessionAssertMethodTarget(t, byeWire, "BYE", lateContact)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(bye, 200, "OK", "", "", ""))
	sessionUDPWrite(t, peer, transport.LocalAddr(), late)
	sessionUDPQuiet(t, peer, 30*time.Millisecond)
	if info := session.Info(); info.State != invite.Confirmed || info.Dialog.RemoteTag != "selected" || !info.Participating {
		t.Fatalf("retiring the original INVITE changed the confirmed primary: %+v", info)
	}
	sessionNoEvent(t, states)
}
