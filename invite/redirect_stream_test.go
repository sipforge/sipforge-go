package invite_test

import (
	"bufio"
	"bytes"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSessionRedirectSendsPendingInviteOnFreshTCPStream(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	udp, originalPeer := sessionUDP(t, endpoint)
	fallbackPeer := redirectRawPeer(t)
	fallback := sessionForkContact(fallbackPeer, "fallback") + ";transport=udp"
	rawListener, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(sessionLoopback))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rawListener.Close() })
	if err := rawListener.SetDeadline(time.Now().Add(sessionTestWait)); err != nil {
		t.Fatal(err)
	}
	peerAddress := rawListener.Addr().(*net.TCPAddr).AddrPort()
	target := "sip:forwarded@" + peerAddress.String() + ";transport=tcp"

	// Hold the public Connected callback until the INVITE transaction admits
	// its pending send. The TCP writer cannot start while publication waits.
	outbound := make(chan sipforge.StreamInfo, 2)
	publish := make(chan struct{})
	publishConnection := sync.OnceFunc(func() { close(publish) })
	defer publishConnection()
	_, err = endpoint.StartTCP(sessionLoopback, sipforge.TCPListenerOptions{
		StateHandler: func(transport *sipforge.Transport, event sipforge.TransportStateEvent) {
			if event != sipforge.TransportStateConnected {
				return
			}
			info, ok := transport.StreamInfo()
			if ok && info.Direction == sipforge.StreamOutbound && info.Peer == peerAddress {
				outbound <- info
				<-publish
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	states := make(chan invite.StateEvent, 8)
	decisions := make(chan redirectObservation, 4)
	transmits := make(chan sipforge.TransactionInfo, 4)
	session, _, _ := sessionClient(t, endpoint, service, udp, originalPeer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			info := tx.Info()
			if info.Method.Kind() == sip.MethodInvite && event.Kind == sipforge.TransactionTransmit && event.State == sipforge.TransactionCalling {
				transmits <- info
			}
		},
		OnRedirect: func(s *invite.Session, event invite.RedirectEvent) invite.RedirectAction {
			decisions <- redirectObserved(s, event)
			return invite.RedirectFollow
		},
	})
	initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), udp, originalPeer)
	sessionState(t, states, invite.Null, invite.Calling)
	firstTx := sessionEvent(t, transmits)
	response := redirectResponse(initial, "original", redirectContact(target, ""), redirectContact(fallback, ";q=0.5"))
	sessionUDPWrite(t, originalPeer, udp.LocalAddr(), response)
	failureACK := redirectReadACK(t, originalPeer, initial, "original")
	redirectDecision(t, decisions, initial, target)
	sessionEvent(t, outbound)
	forwardedTx := sessionEvent(t, transmits)
	if forwardedTx.CSeq != firstTx.CSeq+1 || forwardedTx.Key == firstTx.Key {
		t.Fatalf("redirect did not admit its own TCP INVITE transaction: %+v, prior %+v", forwardedTx, firstTx)
	}
	conn, err := rawListener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	peer := sessionTCPPeer{conn: conn, reader: bufio.NewReader(conn)}
	peer.quiet(t, 25*time.Millisecond)
	sessionUDPWrite(t, originalPeer, udp.LocalAddr(), response)
	if replay := redirectReadACK(t, originalPeer, initial, "original"); !bytes.Equal(replay, failureACK) {
		t.Fatalf("UDP ACK replay changed while TCP connect publication was held: %q, want %q", replay, failureACK)
	}
	publishConnection()

	wire, forwarded := peer.read(t, time.Now().Add(sessionTestWait))
	redirectAssertFreshInvite(t, wire, forwarded, initial, initial, target, sessionHeader(initial, "To"))
	if via := sessionHeader(forwarded, "Via"); !strings.HasPrefix(via, "SIP/2.0/TCP ") {
		t.Fatalf("forwarded INVITE Via = %q, want TCP", via)
	}
	peer.write(t, sessionResponse(forwarded, 486, "Busy Here", "forwarded", "", ""))
	ackWire, ack := peer.read(t, time.Now().Add(sessionTestWait))
	if ack.Method().Kind() != sip.MethodAck || sessionHeader(ack, "Via") != sessionHeader(forwarded, "Via") {
		t.Fatalf("ordinary TCP failure did not receive its transaction ACK: %q", ackWire)
	}
	sessionACKIdentity(t, ack, forwarded, "forwarded")

	redirectDecision(t, decisions, initial, fallback)
	next := redirectReadInvite(t, fallbackPeer, initial, forwarded, fallback, sessionHeader(initial, "To"))
	if via := sessionHeader(next, "Via"); !strings.HasPrefix(via, "SIP/2.0/UDP ") {
		t.Fatalf("fallback INVITE Via = %q, want UDP", via)
	}
	sessionUDPWrite(t, fallbackPeer, udp.LocalAddr(), sessionResponse(next, 200, "OK", "fallback", fallback, sessionAnswer))
	redirectState(t, states, invite.Connecting)
	successACKWire, successACK := sessionUDPRequest(t, fallbackPeer, sip.MethodAck)
	sessionACKIdentity(t, successACK, next, "fallback")
	sessionAssertMethodTarget(t, successACKWire, "ACK", fallback)
	sessionBody(t, successACK, "")
	redirectState(t, states, invite.Confirmed)
	if info := session.Info(); info.Dialog.RemoteTag != "fallback" || !info.Participating {
		t.Fatalf("UDP fallback did not establish the chosen dialog: %+v", info)
	}
	sessionNoEvent(t, decisions)
	sessionNoEvent(t, outbound)
}
