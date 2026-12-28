package invite_test

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const reinviteChangedOffer = "v=0\r\no=fixture 12345 67891 IN IP4 192.0.2.10\r\ns=Description check\r\n" +
	"i=Session level information\r\nu=https://example.test/description\r\ne=fixture@example.test\r\n" +
	"c=IN IP4 192.0.2.20\r\nb=AS:512\r\nt=0 0\r\na=sendrecv\r\na=x-fixture:preserve this value\r\n" +
	"m=audio 49172 RTP/AVP 0 8\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\na=sendonly\r\n" +
	"m=video 51372 RTP/AVP 96\r\nc=IN IP4 192.0.2.21\r\na=rtpmap:96 H264/90000\r\na=recvonly\r\n"

const reinviteChangedAnswer = "v=0\r\no=callee 23456 2 IN IP4 192.0.2.30\r\ns=Answer\r\nc=IN IP4 192.0.2.30\r\nt=0 0\r\n" +
	"m=audio 44502 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=recvonly\r\n" +
	"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n"

type reinviteFixture struct {
	endpoint       *sipforge.Endpoint
	transport      *sipforge.Transport
	peer           *net.UDPConn
	session        *invite.Session
	states         chan invite.StateEvent
	media          chan invite.ExchangeResult
	start          *sip.Message
	local, remote  string
	target, dialog string
}

func establishReinvite(t *testing.T, timers sipforge.TransactionTimers, role sipforge.TransactionRole, options invite.SessionOptions) *reinviteFixture {
	t.Helper()
	endpoint, service := sessionEndpoint(t, timers)
	transport, peer := sessionUDP(t, endpoint)
	f := &reinviteFixture{
		endpoint: endpoint, transport: transport, peer: peer,
		states: make(chan invite.StateEvent, 16), media: make(chan invite.ExchangeResult, 16),
		target: "sip:caller@" + transport.LocalAddr().String(),
	}
	options.OnState = func(_ *invite.Session, event invite.StateEvent) { f.states <- event }
	options.OnExchange = func(_ *invite.Session, event invite.ExchangeResult) { f.media <- event }
	if role == sipforge.TransactionClient {
		host, _, contact := sessionClient(t, endpoint, service, transport, peer, options)
		f.session = host
		f.start = sessionSendInvite(t, host, pionDescription(t, []byte(fullDescription)), transport, peer)
		sessionState(t, f.states, invite.Null, invite.Calling)
		sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(f.start, 200, "OK", "reinvite-peer", contact, sessionAnswer))
		sessionState(t, f.states, invite.Calling, invite.Connecting)
		_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
		sessionState(t, f.states, invite.Connecting, invite.Confirmed)
		f.local, f.remote = sessionHeader(ack, "From"), sessionHeader(ack, "To")
	} else {
		results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", options)
		host, initial, target, sentBy := sessionInitialServerInvite(t, transport, peer, results)
		f.session, f.start, f.target = host, initial, target
		sessionSendResponse(t, host, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
		_, response := sessionUDPRead(t, peer)
		if response.StatusCode() != 200 {
			t.Fatalf("initial response = %d, want 200", response.StatusCode())
		}
		sessionState(t, f.states, invite.Null, invite.Connecting)
		f.local, f.remote = sessionHeader(response, "To"), sessionHeader(response, "From")
		sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, sentBy, "UDP", f.local, sessionRequestSequence, ""))
		sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	}
	f.dialog = sessionHeader(f.start, "Call-ID")
	initial := sessionEvent(t, f.media)
	if initial.Err != nil || initial.Preview || initial.Local == nil || initial.Remote == nil {
		t.Fatalf("initial exchange did not commit media: %+v", initial)
	}
	return f
}

func (f *reinviteFixture) send(t *testing.T, wire []byte) {
	t.Helper()
	sessionUDPWrite(t, f.peer, f.transport.LocalAddr(), wire)
}

func (f *reinviteFixture) request(method, branch string, sequence int, fields string, body []byte) []byte {
	via := fmt.Sprintf("SIP/2.0/UDP %s;branch=z9hG4bK-%s;rport", sessionPeerAddress(f.peer), branch)
	wire := fmt.Appendf(nil, "%s %s SIP/2.0\r\nVia: %s\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\n",
		method, f.target, via, f.remote, f.local, f.dialog, sequence, method)
	if method == "INVITE" && !strings.Contains(fields, "Contact:") {
		wire = fmt.Appendf(wire, "Contact: <sip:remote@%s>\r\n", sessionPeerAddress(f.peer))
	}
	wire = fmt.Appendf(wire, "%sContent-Length: %d\r\n\r\n", fields, len(body))
	return append(wire, body...)
}

func (f *reinviteFixture) checkSession(t *testing.T, key sipforge.DialogKey) {
	t.Helper()
	if got := f.session.Info(); got.State != invite.Confirmed || got.Dialog != key || !got.Participating {
		t.Fatalf("modification changed established session identity or state: %+v", got)
	}
	sessionNoEvent(t, f.states)
}

func (f *reinviteFixture) outgoing(t *testing.T, offer *sdp.SessionDescription, options invite.ReinviteOptions) *sip.Message {
	t.Helper()
	out, err := f.session.PrepareReinvite(offer)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendReinvite(t.Context(), out, options); err != nil {
		out.Release()
		t.Fatal(err)
	}
	_, request := sessionUDPRequest(t, f.peer, sip.MethodInvite)
	return request
}

func (f *reinviteFixture) response(t *testing.T, sequence int, code int) ([]byte, *sip.Message) {
	t.Helper()
	wantCSeq := fmt.Sprintf("%d INVITE", sequence)
	deadline := time.Now().Add(sessionTestWait)
	for {
		wire, reply := sessionUDPReadUntil(t, f.peer, deadline)
		if reply.StatusCode() == code && sessionHeader(reply, "CSeq") == wantCSeq {
			return wire, reply
		}
		if reply.StatusCode() != 100 || code == 100 {
			t.Fatalf("expected %d response to %s, received %q", code, wantCSeq, wire)
		}
	}
}

func (f *reinviteFixture) checkMedia(t *testing.T, wantsLocal, wantsRemote string) {
	t.Helper()
	local, remote := f.session.Descriptions()
	requireDescription(t, local, []byte(wantsLocal))
	requireDescription(t, remote, []byte(wantsRemote))
	local.Origin.SessionVersion = 0
	remote.MediaDescriptions[0].MediaName.Port.Value = 0
	local, remote = f.session.Descriptions()
	requireDescription(t, local, []byte(wantsLocal))
	requireDescription(t, remote, []byte(wantsRemote))
}

func requireReinviteSDP(t *testing.T, message *sip.Message, want string) {
	t.Helper()
	if message.Body() == nil {
		t.Fatal("wire message has no description")
	}
	requireDescription(t, pionDescription(t, message.Body().Bytes()), []byte(want))
}

func requireReinviteSuccessfulMedia(t *testing.T, media <-chan invite.ExchangeResult) {
	t.Helper()
	result := sessionEvent(t, media)
	if result.Err != nil || result.Preview || result.Local == nil || result.Remote == nil {
		t.Fatalf("modification did not report committed media: %+v", result)
	}
}

func (f *reinviteFixture) quietExceptTrying(t *testing.T, duration time.Duration) {
	t.Helper()
	if err := f.peer.SetReadDeadline(time.Now().Add(duration)); err != nil {
		t.Fatal(err)
	}
	var datagram [8192]byte
	for {
		n, _, err := f.peer.ReadFromUDPAddrPort(datagram[:])
		if err != nil {
			var networkError net.Error
			if !errors.As(err, &networkError) || !networkError.Timeout() {
				t.Fatal(err)
			}
			return
		}
		wire := datagram[:n]
		if reply := parseDescriptionMessage(t, wire); reply.StatusCode() != 100 {
			t.Fatalf("delegating without an answer sent %q", wire)
		}
	}
}
