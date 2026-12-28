package invite_test

import (
	"bytes"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const updateMethod = "UPDATE"
const updateAllow = "Allow: INVITE, ACK, BYE, PRACK, UPDATE\r\n"

type updateTestEvent struct {
	info   sipforge.TransactionInfo
	kind   sipforge.TransactionEventKind
	state  sipforge.TransactionState
	status int
	err    error
}

type updateTestPeer struct {
	transport     *sipforge.Transport
	peer          *net.UDPConn
	session       *invite.Session
	states        chan invite.StateEvent
	media         chan invite.ExchangeResult
	notifications chan any
	events        chan updateTestEvent
	initial       *sip.Message
	role          sipforge.TransactionRole
	local, remote string
	localContact  string
	peerContact   string
}

func openUpdatePeer(t *testing.T, timers sipforge.TransactionTimers, role sipforge.TransactionRole, offer, peerFields string) *updateTestPeer {
	t.Helper()
	return openUpdatePeerWithMode(t, timers, role, offer, peerFields, invite.UpdateManual)
}

func openUpdatePeerWithMode(t *testing.T, timers sipforge.TransactionTimers, role sipforge.TransactionRole, offer, peerFields string, mode invite.UpdateMode) *updateTestPeer {
	t.Helper()
	return openUpdatePeerConfigured(t, timers, role, offer, peerFields, mode, nil)
}

func openUpdatePeerConfigured(t *testing.T, timers sipforge.TransactionTimers, role sipforge.TransactionRole, offer, peerFields string, mode invite.UpdateMode, redirect func(*invite.Session, invite.RedirectEvent) invite.RedirectAction) *updateTestPeer {
	t.Helper()
	endpoint, service := sessionEndpoint(t, timers)
	if err := service.EnableReliableProgress(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := service.EnableUpdate(); err != nil {
			t.Fatal(err)
		}
	}
	if !endpoint.HasCapability(sip.HeaderAllow, []byte(updateMethod)) {
		t.Fatal("enabled endpoint omitted UPDATE from its Allow capabilities")
	}
	transport, peer := sessionUDP(t, endpoint)
	f := &updateTestPeer{
		transport: transport, peer: peer, role: role,
		states: make(chan invite.StateEvent, 16), media: make(chan invite.ExchangeResult, 16),
		notifications: make(chan any, 16), events: make(chan updateTestEvent, 64),
	}
	options := invite.SessionOptions{
		Reliability: invite.ReliabilitySupported,
		OnRedirect:  redirect,
		OnState:     func(_ *invite.Session, event invite.StateEvent) { f.states <- event },
		OnExchange:  func(_ *invite.Session, result invite.ExchangeResult) { f.media <- result },
		OnOfferDetail: func(_ *invite.Session, offer invite.OfferEvent) {
			f.notifications <- offer
		},
		OnUpdate: func(_ *invite.Session, event invite.UpdateEvent) invite.UpdateMode {
			f.notifications <- event
			return mode
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			info := tx.Info()
			switch string(info.Method.Token()) {
			case "PRACK", updateMethod, "INVITE":
				f.events <- updateTestEvent{info: info, kind: event.Kind, state: event.State, status: event.StatusCode, err: event.Err}
			}
		},
	}
	if role == sipforge.TransactionClient {
		session, _, contact := sessionClient(t, endpoint, service, transport, peer, options)
		f.session, f.peerContact = session, contact
		f.localContact = "sip:caller@" + transport.LocalAddr().String()
		var sdpOffer *sdp.SessionDescription
		if offer != "" {
			sdpOffer = pionDescription(t, []byte(offer))
		}
		f.initial = sessionSendInvite(t, session, sdpOffer, transport, peer)
		f.local = sessionHeader(f.initial, "From")
		f.remote = sessionHeader(f.initial, "To") + ";tag=update-peer"
		sessionState(t, f.states, invite.Null, invite.Calling)
		return f
	}

	f.localContact = "sip:callee@" + transport.LocalAddr().String()
	f.peerContact = "sip:caller@" + sessionPeerAddress(peer).String()
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", options)
	var body []byte
	if offer != "" {
		peerFields += sdpField
		body = marshalDescription(t, pionDescription(t, []byte(offer)))
	}
	request := sessionWireInvite(f.localContact, f.peerContact, sessionPeerAddress(peer).String(), "UDP", peerFields, body)
	f.initial = parseDescriptionMessage(t, request)
	f.remote = sessionHeader(f.initial, "From")
	f.send(t, request)
	f.session = sessionServer(t, results)
	if offer != "" {
		f.requireOffer(t, offer)
	}
	return f
}

func (f *updateTestPeer) confirm(t *testing.T, peerFields string) {
	t.Helper()
	if f.role == sipforge.TransactionClient {
		f.send(t, reliableResponse(f.initial, 200, "update-peer", f.peerContact, peerFields, sessionAnswer))
		sessionState(t, f.states, invite.Calling, invite.Connecting)
		sessionUDPRequest(t, f.peer, sip.MethodAck)
	} else {
		sessionSendResponse(t, f.session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
		_, response := f.readReply(t, 200, sessionHeader(f.initial, "CSeq"))
		f.local = sessionHeader(response, "To")
		sessionState(t, f.states, invite.Null, invite.Connecting)
		f.ackInitial(t, "")
	}
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	f.requireMedia(t)
}

func (f *updateTestPeer) send(t *testing.T, wire []byte) {
	t.Helper()
	sessionUDPWrite(t, f.peer, f.transport.LocalAddr(), wire)
}

func (f *updateTestPeer) request(method string, sequence int, branch, contact, fields, body string) []byte {
	via := fmt.Sprintf("SIP/2.0/UDP %s;branch=z9hG4bK-%s;rport", sessionPeerAddress(f.peer), branch)
	if contact != "" {
		fields += fmt.Sprintf("Contact: <%s>\r\n", contact)
	}
	if body != "" {
		fields += sdpField
	}
	return fmt.Appendf(nil, "%s %s SIP/2.0\r\nVia: %s\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\n%sContent-Length: %d\r\n\r\n%s", method,
		f.localContact, via, f.remote, f.local, sessionHeader(f.initial, "Call-ID"), sequence, method, fields, len(body), body)
}

func (f *updateTestPeer) ackInitial(t *testing.T, body string) {
	t.Helper()
	f.send(t, sessionWireACK(f.localContact, sessionPeerAddress(f.peer).String(), "UDP", f.local, sessionRequestSequence, body))
}

func (f *updateTestPeer) readReply(t *testing.T, code int, cseq string, exactRepeats ...[]byte) ([]byte, *sip.Message) {
	t.Helper()
	deadline := time.Now().Add(sessionTestWait)
	for {
		wire, reply := sessionUDPReadUntil(t, f.peer, deadline)
		actualCSeq := sessionHeader(reply, "CSeq")
		if reply.StatusCode() == code && actualCSeq == cseq {
			return wire, reply
		}
		allowed := reply.StatusCode() == 100 && cseq == actualCSeq
		for _, repeat := range exactRepeats {
			allowed = allowed || bytes.Equal(wire, repeat)
		}
		if !allowed {
			t.Fatalf("reply = %q, want %d %s", wire, code, cseq)
		}
	}
}

func (f *updateTestPeer) requireOffer(t *testing.T, want string) invite.OfferEvent {
	t.Helper()
	notice := sessionEvent(t, f.notifications)
	offer, ok := notice.(invite.OfferEvent)
	if !ok {
		t.Fatalf("first notification = %+v, want media offer", notice)
	}
	requireDescription(t, offer.Description, []byte(want))
	return offer
}

func (f *updateTestPeer) requireControl(t *testing.T, sequence uint32, wantOffer string) {
	t.Helper()
	notice := sessionEvent(t, f.notifications)
	event, ok := notice.(invite.UpdateEvent)
	if !ok || event.CSeq != sequence || event.Request == nil || string(event.Request.Method().Token()) != updateMethod {
		t.Fatalf("response control = %+v, want owned UPDATE at CSeq %d", notice, sequence)
	}
	if wantOffer == "" {
		if event.Offer != nil {
			t.Fatal("bodyless UPDATE control reported an offer")
		}
	} else {
		requireDescription(t, event.Offer, []byte(wantOffer))
	}
}

func (f *updateTestPeer) requireEvent(t *testing.T, method string, kind sipforge.TransactionEventKind, status int, sequence uint32) updateTestEvent {
	t.Helper()
	deadline := time.NewTimer(sessionTestWait)
	defer deadline.Stop()
	for {
		select {
		case event := <-f.events:
			if string(event.info.Method.Token()) == method && event.kind == kind && (status < 0 || event.status == status) &&
				(sequence == 0 || event.info.CSeq == sequence) {
				return event
			}
		case <-deadline.C:
			t.Fatalf("missing %s event kind=%v status=%d CSeq=%d", method, kind, status, sequence)
		}
	}
}

func (f *updateTestPeer) requireMedia(t *testing.T) invite.ExchangeResult {
	t.Helper()
	result := sessionEvent(t, f.media)
	if result.Err != nil || result.Preview || result.Local == nil || result.Remote == nil {
		t.Fatalf("media result = %+v, want committed descriptions", result)
	}
	return result
}

func (f *updateTestPeer) sendUpdate(t *testing.T, offer *sdp.SessionDescription, contact string, options invite.UpdateOptions) *sip.Message {
	t.Helper()
	draft, err := f.session.PrepareUpdate(offer)
	if err != nil {
		t.Fatal(err)
	}
	if contact != "" {
		setReinviteContact(t, draft.Message(), "<"+contact+">")
	}
	if err := f.session.SendUpdate(t.Context(), draft, options); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	wire, request := sessionUDPRead(t, f.peer)
	if string(request.Method().Token()) != updateMethod {
		t.Fatalf("outgoing request = %q, want UPDATE", wire)
	}
	if value := sessionHeader(request, "Contact"); value == "" || contact != "" && value != "<"+contact+">" {
		t.Fatalf("UPDATE Contact = %q, expected nonempty replacement %q", value, contact)
	}
	return request
}

func requireUpdateBlocked(t *testing.T, session *invite.Session, offer *sdp.SessionDescription) {
	t.Helper()
	draft, err := session.PrepareUpdate(offer)
	if draft != nil {
		draft.Release()
	}
	if draft != nil || err == nil {
		t.Fatalf("ineligible UPDATE preparation = %v, %v", draft, err)
	}
}

func requireUpdateTarget(t *testing.T, message *sip.Message, target, route string) {
	t.Helper()
	uri, err := sip.ParseURI([]byte(target), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !message.RequestURI().Match(uri, sip.SIPURIMatchOptions{Protocol: true}) || sessionHeader(message, "Route") != route {
		t.Fatalf("request did not retain route %q and target %q (Route = %q)", route, target, sessionHeader(message, "Route"))
	}
}

func checkUpdateDescriptions(t *testing.T, session *invite.Session, local, remote string) {
	t.Helper()
	gotLocal, gotRemote := session.Descriptions()
	requireDescription(t, gotLocal, []byte(local))
	requireDescription(t, gotRemote, []byte(remote))
}
