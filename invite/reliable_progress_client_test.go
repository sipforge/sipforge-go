package invite_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReliableProgressClientOrdersGapAndPRACKTransactions(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	if err := service.EnableReliableProgress(); err != nil {
		t.Fatal(err)
	}
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 16)
	prackOutcomes := make(chan uint32, 8)
	session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		Reliability: invite.ReliabilitySupported,
		OnState:     func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			info := tx.Info()
			if string(info.Method.Token()) == "PRACK" && event.Kind == sipforge.TransactionReceive && event.StatusCode == 200 {
				prackOutcomes <- info.CSeq
			}
		},
	})
	request := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	send := func(wire []byte) {
		t.Helper()
		sessionUDPWrite(t, peer, transport.LocalAddr(), wire)
	}
	to := sessionHeader(request, "To") + ";tag=reliable-peer"
	route := "<sip:edge@" + sessionPeerAddress(peer).String() + ";lr>"
	routeField := "Record-Route: " + route + "\r\n"
	send(reliableProvisional(request, 100, "", "", 298, ""))
	send(reliableResponse(request, 183, "reliable-peer", contact, "RSeq: 299\r\n"+routeField, sessionAnswer))
	sessionState(t, states, invite.Calling, invite.Early)
	send(reliableProvisional(request, 183, "reliable-peer", contact, 2147483648, ""))
	sessionUDPQuiet(t, peer, 30*time.Millisecond)

	first := reliableResponse(request, 183, "reliable-peer", contact, "Require: 100rel\r\nRSeq: 300\r\n"+routeField, sessionAnswer)
	send(first)
	prackWire, prack := readReliablePRACK(t, peer, request, 300, to, contact)
	if selected := sessionHeader(prack, "Route"); selected != route {
		t.Fatalf("PRACK Route = %q, want early dialog route %q", selected, route)
	}
	sessionBody(t, prack, "")
	// A retransmitted ordinary PRACK transaction is distinct from a new
	// request assembled for a repeated reliable INVITE response.
	retry, _ := readReliablePRACK(t, peer, request, 300, to, contact)
	if !bytes.Equal(prackWire, retry) {
		t.Fatal("PRACK transaction did not retransmit its exact request")
	}
	send(sessionResponse(prack, 200, "OK", "", "", ""))
	previous := sessionEvent(t, prackOutcomes)
	if session.Info().State != invite.Early {
		t.Fatalf("PRACK success moved the INVITE session to %v", session.Info().State)
	}

	ahead := reliableProvisional(request, 183, "reliable-peer", contact, 302, "")
	send(first)
	send(ahead)
	sessionUDPQuiet(t, peer, 35*time.Millisecond)
	send(reliableProvisional(request, 180, "reliable-peer", contact, 301, ""))
	_, prack301 := readReliablePRACK(t, peer, request, 301, to, contact)
	send(sessionResponse(prack301, 200, "OK", "", "", ""))
	sequence301 := sessionEvent(t, prackOutcomes)
	_, prack302 := readReliablePRACK(t, peer, request, 302, to, contact)
	send(sessionResponse(prack302, 200, "OK", "", "", ""))
	sequence302 := sessionEvent(t, prackOutcomes)
	if sequence301 != previous+1 || sequence302 != sequence301+1 || sessionHeader(prack301, "Via") == sessionHeader(prack302, "Via") {
		t.Fatalf("successive PRACK identities did not advance independently: %d, %d, %d", previous, sequence301, sequence302)
	}
	send(ahead)
	sessionUDPQuiet(t, peer, 35*time.Millisecond)
	sessionNoEvent(t, states)

	send(sessionResponse(request, 200, "OK", "reliable-peer", contact, ""))
	sessionState(t, states, invite.Early, invite.Connecting)
	_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, request, "reliable-peer")
	sessionBody(t, ack, "")
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	local, remote := session.Descriptions()
	requireDescription(t, local, []byte(fullDescription))
	requireDescription(t, remote, []byte(sessionAnswer))
}

func TestReliableProgressClientLateOfferAnsweredInPRACK(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	if err := service.EnableReliableProgress(); err != nil {
		t.Fatal(err)
	}
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 16)
	offers := make(chan invite.OfferEvent, 4)
	session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		Reliability:   invite.ReliabilityRequired,
		OnState:       func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnOfferDetail: func(_ *invite.Session, event invite.OfferEvent) { offers <- event },
	})
	request := sessionSendInvite(t, session, nil, transport, peer)
	sessionBody(t, request, "")
	sessionState(t, states, invite.Null, invite.Calling)
	send := func(wire []byte) {
		t.Helper()
		sessionUDPWrite(t, peer, transport.LocalAddr(), wire)
	}
	to := sessionHeader(request, "To") + ";tag=reliable-offerer"
	send(reliableProvisional(request, 183, "reliable-offerer", contact, 17, fullDescription))
	sessionState(t, states, invite.Calling, invite.Early)
	event := sessionEvent(t, offers)
	requireDescription(t, event.Description, []byte(fullDescription))
	if event.CSeq != session.Info().CSeq {
		t.Fatalf("offer did not identify original INVITE CSeq: %+v", event)
	}
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
	if err := session.SetAnswer(pionDescription(t, []byte(sessionAnswer))); err != nil {
		t.Fatal(err)
	}
	_, prack := readReliablePRACK(t, peer, request, 17, to, contact)
	requireReinviteSDP(t, prack, sessionAnswer)
	// Receipt of the INVITE final may precede the distinct PRACK final.
	send(sessionResponse(request, 200, "OK", "reliable-offerer", contact, ""))
	sessionState(t, states, invite.Early, invite.Connecting)
	_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, request, "reliable-offerer")
	sessionBody(t, ack, "")
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	send(sessionResponse(prack, 200, "OK", "", "", ""))
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
	local, remote := session.Descriptions()
	requireDescription(t, local, []byte(sessionAnswer))
	requireDescription(t, remote, []byte(fullDescription))
	sessionNoEvent(t, offers)
	sessionNoEvent(t, states)
}

func TestReliableProgressNegotiatedReinviteAnswersIn183(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	if err := service.EnableReliableProgress(); err != nil {
		t.Fatal(err)
	}
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 16)
	session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		Reliability: invite.ReliabilityRequired,
		OnState:     func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	send := func(wire []byte) {
		t.Helper()
		sessionUDPWrite(t, peer, transport.LocalAddr(), wire)
	}
	send(reliableResponse(initial, 200, "reliable-dialog", contact, "Supported: 100rel\r\nAllow: INVITE, ACK, PRACK\r\n", sessionAnswer))
	sessionState(t, states, invite.Calling, invite.Connecting)
	sessionUDPRequest(t, peer, sip.MethodAck)
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	key := session.Info().Dialog
	draft, err := session.PrepareReinvite(pionDescription(t, []byte(reinviteChangedOffer)))
	if err != nil {
		t.Fatal(err)
	}
	if err := session.SendReinvite(t.Context(), draft, invite.ReinviteOptions{}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	_, request := sessionUDPRequest(t, peer, sip.MethodInvite)
	requireReinviteSDP(t, request, reinviteChangedOffer)
	if !reliableContains(request, "Require", reliableOption) {
		t.Fatal("re-INVITE did not apply the requiring session policy")
	}
	send(reliableProvisional(request, 183, "", contact, 25, reinviteChangedAnswer))
	_, prack := readReliablePRACK(t, peer, request, 25, sessionHeader(request, "To"), contact)
	sessionBody(t, prack, "")
	send(sessionResponse(prack, 200, "OK", "", "", ""))
	final := sessionResponse(request, 200, "OK", "", contact, "")
	send(final)
	ackWire, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, request, "reliable-dialog")
	sessionBody(t, ack, "")
	send(final)
	replay, _ := sessionUDPRequest(t, peer, sip.MethodAck)
	if !bytes.Equal(replay, ackWire) {
		t.Fatal("re-INVITE ACK replay differed after reliable progress")
	}
	if info := session.Info(); info.State != invite.Confirmed || info.Dialog != key {
		t.Fatalf("negotiated re-INVITE changed established dialog: %+v", info)
	}
	local, remote := session.Descriptions()
	requireDescription(t, local, []byte(reinviteChangedOffer))
	requireDescription(t, remote, []byte(reinviteChangedAnswer))
	sessionNoEvent(t, states)
}
