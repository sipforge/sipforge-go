package invite_test

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const reliableOption = "100rel"

type reliableProgressServer struct {
	session     *invite.Session
	transport   *sipforge.Transport
	peer        *net.UDPConn
	initial     *sip.Message
	target      string
	peerContact string
	local       string
	states      chan invite.StateEvent
	media       chan invite.ExchangeResult
}

func newReliableProgressServer(t *testing.T, timers sipforge.TransactionTimers, options invite.SessionOptions, fields, body string) *reliableProgressServer {
	t.Helper()
	endpoint, service := sessionEndpoint(t, timers)
	if err := service.EnableReliableProgress(); err != nil {
		t.Fatal(err)
	}
	transport, peer := sessionUDP(t, endpoint)
	f := &reliableProgressServer{
		transport: transport, peer: peer,
		target: "sip:callee@" + transport.LocalAddr().String(), peerContact: "sip:caller@" + sessionPeerAddress(peer).String(),
		states: make(chan invite.StateEvent, 16), media: make(chan invite.ExchangeResult, 16),
	}
	options.OnState = func(_ *invite.Session, event invite.StateEvent) { f.states <- event }
	options.OnExchange = func(_ *invite.Session, result invite.ExchangeResult) { f.media <- result }
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", options)
	if body != "" {
		fields += sdpField
		body = string(marshalDescription(t, pionDescription(t, []byte(body))))
	}
	initial := sessionWireInvite(f.target, f.peerContact, sessionPeerAddress(peer).String(), "UDP", fields, []byte(body))
	f.send(t, initial)
	f.initial = parseDescriptionMessage(t, initial)
	f.session = sessionServer(t, results)
	return f
}

func (f *reliableProgressServer) send(t *testing.T, wire []byte) {
	t.Helper()
	sessionUDPWrite(t, f.peer, f.transport.LocalAddr(), wire)
}

func (f *reliableProgressServer) respond(t *testing.T, code int, description *sdp.SessionDescription) {
	t.Helper()
	sessionSendResponse(t, f.session, f.session.Info().State, code, sip.DefaultReasonPhrase(code), description)
}

func (f *reliableProgressServer) prack(sequence int, branch, rack, body string) []byte {
	via := fmt.Sprintf("SIP/2.0/UDP %s;branch=z9hG4bK-%s;rport", sessionPeerAddress(f.peer), branch)
	var fields string
	if rack != "" {
		fields += "RAck: " + rack + "\r\n"
	}
	if body != "" {
		fields += sdpField
	}
	return fmt.Appendf(nil, "PRACK %s SIP/2.0\r\nVia: %s\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d PRACK\r\n%sContent-Length: %d\r\n\r\n%s",
		f.target, via, sessionHeader(f.initial, "From"), f.local, sessionHeader(f.initial, "Call-ID"), sequence, fields, len(body), body)
}

func (f *reliableProgressServer) ackInitial(t *testing.T) {
	t.Helper()
	f.send(t, sessionWireACK(f.target, sessionPeerAddress(f.peer).String(), "UDP", f.local, sessionRequestSequence, ""))
}

func (f *reliableProgressServer) readInitialProgress(t *testing.T, code int, reliable bool) ([]byte, *sip.Message, uint32) {
	t.Helper()
	wire, response := sessionUDPRead(t, f.peer)
	if response.StatusCode() != code || sessionHeader(response, "CSeq") != sessionHeader(f.initial, "CSeq") {
		t.Fatalf("initial progress = %q, want %d to INVITE", wire, code)
	}
	seq := requireReliableProgressField(t, response, reliable)
	if code > 100 {
		f.local = sessionHeader(response, "To")
	}
	return wire, response, seq
}

func reliableContains(message sessionHeaders, field, token string) bool {
	return slices.ContainsFunc(sessionVerifyFieldValues(message, field), func(value string) bool {
		return strings.EqualFold(value, token)
	})
}

func requireReliableProgressField(t *testing.T, response *sip.Message, reliable bool) uint32 {
	t.Helper()
	require := reliableContains(response, "Require", reliableOption)
	value := sessionHeader(response, "RSeq")
	if (value != "") != reliable || require != reliable {
		t.Fatalf("response reliability Require = %q, RSeq = %q, want reliable=%t", sessionHeader(response, "Require"), value, reliable)
	}
	if !reliable {
		return 0
	}
	sequence, err := strconv.ParseUint(value, 10, 32)
	if err != nil || sequence == 0 || !strings.Contains(sessionHeader(response, "To"), ";tag=") {
		t.Fatalf("reliable response RSeq = %q, To = %q", value, sessionHeader(response, "To"))
	}
	return uint32(sequence)
}

func reliableRAck(responseSequence uint32, invitation *sip.Message) string {
	return fmt.Sprintf("%d %s", responseSequence, sessionHeader(invitation, "CSeq"))
}

func reliableResponse(request *sip.Message, code int, tag, contact, fields, body string) []byte {
	headers, _, _ := strings.Cut(string(sessionResponse(request, code, sip.DefaultReasonPhrase(code), tag, contact, "")), "Content-Length:")
	if body != "" {
		fields += sdpField
	}
	return fmt.Appendf(nil, "%s%sContent-Length: %d\r\n\r\n%s", headers, fields, len(body), body)
}

func reliableProvisional(request *sip.Message, code int, tag, contact string, sequence uint32, body string) []byte {
	return reliableResponse(request, code, tag, contact, fmt.Sprintf("Require: 100rel\r\nRSeq: %d\r\n", sequence), body)
}

func readReliablePRACK(t *testing.T, peer *net.UDPConn, invitation *sip.Message, rseq uint32, to, target string) ([]byte, *sip.Message) {
	t.Helper()
	uri, err := sip.ParseURI([]byte(target), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(sessionTestWait)
	for {
		wire, request := sessionUDPReadUntil(t, peer, deadline)
		if request.Method().Kind() == sip.MethodInvite && sessionHeader(request, "CSeq") == sessionHeader(invitation, "CSeq") {
			continue
		}
		if string(request.Method().Token()) != "PRACK" || sessionHeader(request, "RAck") != reliableRAck(rseq, invitation) {
			t.Fatalf("PRACK request = %q, want RAck %q", wire, reliableRAck(rseq, invitation))
		}
		if sessionHeader(request, "Call-ID") != sessionHeader(invitation, "Call-ID") || sessionHeader(request, "To") != to ||
			sessionHeader(request, "From") != sessionHeader(invitation, "From") ||
			sessionHeader(request, "Via") == sessionHeader(invitation, "Via") {
			t.Fatalf("PRACK did not use independent branch and matching dialog: %q", wire)
		}
		if !request.RequestURI().Match(uri, sip.SIPURIMatchOptions{Protocol: true}) {
			t.Fatalf("PRACK did not use dialog target %q: %q", target, wire)
		}
		rackCSeq, _, _ := strings.Cut(sessionHeader(invitation, "CSeq"), " ")
		prackCSeq, _, _ := strings.Cut(sessionHeader(request, "CSeq"), " ")
		incoming, err1 := strconv.ParseUint(rackCSeq, 10, 32)
		outgoing, err2 := strconv.ParseUint(prackCSeq, 10, 32)
		if err1 != nil || err2 != nil || incoming >= outgoing {
			t.Fatalf("PRACK CSeq %q must advance INVITE CSeq %q", prackCSeq, rackCSeq)
		}
		return wire, request
	}
}
