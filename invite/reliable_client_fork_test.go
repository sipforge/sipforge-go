package invite_test

import (
	"bytes"
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReliableProgressClientKeepsFirstForkThroughPRACKAdmission(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
	if err := service.EnableReliableProgress(); err != nil {
		t.Fatal(err)
	}
	transport, peer := sessionUDP(t, endpoint)
	const firstHost = "reliable-first.example.test"
	firstContact := "sip:first@" + firstHost + ":" + strconv.Itoa(int(sessionPeerAddress(peer).Port()))
	secondContact := sessionForkContact(peer, "second")
	candidate := sipforge.LocationCandidate{Address: sessionPeerAddress(peer), Transport: sipforge.TransportUDP}
	lookup := make(chan func(), 1)
	var held atomic.Bool
	if err := endpoint.SetLocationProvider(func(_ context.Context, target sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		finish := func() { complete([]sipforge.LocationCandidate{candidate}, nil) }
		if target.Host == firstHost && !held.Swap(true) {
			lookup <- finish
			return
		}
		finish()
	}); err != nil {
		t.Fatal(err)
	}

	states := make(chan invite.StateEvent, 16)
	finals := make(chan struct{}, 4)
	transmitted := make(chan struct{}, 1)
	resume := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		Reliability: invite.ReliabilitySupported,
		OnState:     func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			method := tx.Info().Method
			if method.Kind() == sip.MethodInvite && event.Kind == sipforge.TransactionReceive && event.StatusCode == 200 {
				finals <- struct{}{}
			}
			if string(method.Token()) == "PRACK" && event.Kind == sipforge.TransactionTransmit {
				transmitted <- struct{}{}
				<-resume
			}
		},
	})
	request := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	send := func(message []byte) { sessionUDPWrite(t, peer, transport.LocalAddr(), message) }
	send(reliableProvisional(request, 183, "first", firstContact, 101, sessionAnswer))
	sessionForkResponse(t, states, invite.Calling, invite.Early, "first")
	finishLookup := sessionEvent(t, lookup)
	send(sessionResponse(request, 180, "Ringing", "second", secondContact, ""))
	sessionForkResponse(t, states, invite.Early, invite.Early, "second")

	done := make(chan struct{})
	go func() {
		defer close(done)
		finishLookup()
	}()
	defer func() {
		unblock()
		<-done
	}()
	sessionEvent(t, transmitted)
	_, prack := readReliablePRACK(t, peer, request, 101, sessionHeader(request, "To")+";tag=first", firstContact)
	firstFinal := sessionResponse(request, 200, "OK", "first", firstContact, "")
	for range 3 {
		send(firstFinal)
	}
	send(sessionResponse(request, 200, "OK", "second", secondContact, sessionAnswer))
	for range 4 {
		sessionEvent(t, finals)
	}
	unblock()

	sessionForkResponse(t, states, invite.Early, invite.Connecting, "first")
	ackWire, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, request, "first")
	sessionBody(t, ack, "")
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	for range 2 {
		repeated, _ := sessionUDPRequest(t, peer, sip.MethodAck)
		if !bytes.Equal(ackWire, repeated) {
			t.Fatalf("parked success replay changed ACK bytes: first %q and repeat %q", ackWire, repeated)
		}
	}
	_, otherACK := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, otherACK, request, "second")
	byeWire, bye := sessionUDPRequest(t, peer, sip.MethodBye)
	sessionAssertMethodTarget(t, byeWire, "BYE", secondContact)
	send(sessionResponse(bye, 200, "OK", "", "", ""))
	send(sessionResponse(prack, 200, "OK", "", "", ""))
	if info := session.Info(); info.State != invite.Confirmed || info.Dialog.RemoteTag != "first" {
		t.Fatalf("session did not preserve the first success: %+v", info)
	}
}
