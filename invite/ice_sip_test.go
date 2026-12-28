package invite_test

import (
	"bufio"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

type iceSIPTestFlow struct {
	endpoint *sipforge.Endpoint
	service  *invite.Service
	udp      *sipforge.Transport
	peer     *net.UDPConn
	states   chan invite.StateEvent
	offers   chan invite.OfferEvent
	media    chan invite.ExchangeResult
}

func iceSIPTestOptions(flow iceSIPTestFlow) invite.SessionOptions {
	return invite.SessionOptions{
		OnState:       func(_ *invite.Session, ev invite.StateEvent) { flow.states <- ev },
		OnOfferDetail: func(_ *invite.Session, ev invite.OfferEvent) { flow.offers <- ev },
		OnExchange:    func(_ *invite.Session, ev invite.ExchangeResult) { flow.media <- ev },
	}
}

func requireICESIPProfile(t *testing.T, description *sdp.SessionDescription, answer bool) {
	t.Helper()
	sections := iceSections(t, description)
	if len(sections) != 2 {
		t.Fatalf("wire SDP has %d ICE media sections, want ordered audio and video", len(sections))
	}
	if answer {
		requireICEScopedSection(t, sections[0], "audio", iceAnswerUfrag, iceAnswerPwd, iceAnswerAudioCandidates, false)
		requireICEScopedSection(t, sections[1], "video", iceAnswerVideoUfrag, iceVideoPwd, iceAnswerVideoCandidates, true)
	} else {
		requireICEScopedSection(t, sections[0], "audio", iceOfferUfrag, iceOfferPwd, iceOfferAudioCandidates, true)
		requireICEScopedSection(t, sections[1], "video", iceVideoUfrag, iceOfferPwd, iceOfferVideoCandidates, false)
	}
	options, _ := description.Attribute("ice-options")
	if options != "trickle ice2" {
		t.Fatalf("full ICE SDP lost options: %q", options)
	}
	for i, medium := range description.MediaDescriptions {
		if _, mux := medium.Attribute("rtcp-mux"); !mux {
			t.Fatalf("wire SDP lost RTCP multiplexing on section %d", i)
		}
	}
}

func requireICESIPMessage(t *testing.T, message *sip.Message, expected []byte, answer bool) {
	t.Helper()
	if message.Body() == nil {
		t.Fatal("SIP packet has no ICE SDP entity")
	}
	requireDescriptionMedia(t, message.Body().MediaType(), "application", "sdp")
	parsed := pionDescription(t, message.Body().Bytes())
	requireDescription(t, parsed, expected)
	requireICESIPProfile(t, parsed, answer)
}

func requireICECommittedMedia(t *testing.T, events <-chan invite.ExchangeResult, local, remote []byte) {
	t.Helper()
	result := sessionEvent(t, events)
	if result.Err != nil || result.Preview {
		t.Fatalf("ICE negotiation reported a noncommitted media result: %+v", result)
	}
	requireDescription(t, result.Local, local)
	requireDescription(t, result.Remote, remote)
}

func startICEOfferedCallerOnTCP(t *testing.T, flow iceSIPTestFlow, offer []byte) (*invite.Session, *sip.Message, string, sessionTCPPeer) {
	t.Helper()
	factory, err := flow.endpoint.StartTCP(sessionLoopback, sipforge.TCPListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(sessionLoopback))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	address := listener.Addr().(*net.TCPAddr).AddrPort()
	transport, err := flow.endpoint.AcquireTCP(address, sipforge.TCPAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	if err := listener.SetDeadline(time.Now().Add(sessionTestWait)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	peer := sessionTCPPeer{conn: conn, reader: bufio.NewReader(conn)}

	contact := "sip:callee@" + address.String() + ";transport=tcp"
	dialog, err := flow.endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:callee@example.test>"),
		ContactText: []byte("<sip:caller@" + factory.LocalAddr().String() + ";transport=tcp>"), TargetText: []byte(contact),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dialog.Release)
	session, err := flow.service.NewClient(dialog, iceSIPTestOptions(flow))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Release() })
	out, err := session.PrepareInvite(pionDescription(t, offer))
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err := session.SendInvite(t.Context(), out, transport, address, invite.ClientSendOptions{})
	if err != nil {
		out.Release()
		t.Fatal(err)
	}
	if !pending && result.Err != nil {
		t.Fatal(result.Err)
	}
	wire, request := peer.read(t, time.Now().Add(sessionTestWait))
	if request.Method().Kind() != sip.MethodInvite {
		t.Fatalf("first ICE TCP request = %q, want INVITE", wire)
	}
	return session, request, contact, peer
}

func exerciseICECaller(t *testing.T, flow iceSIPTestFlow, delayed bool, offer, answer []byte) *invite.Session {
	t.Helper()
	var session *invite.Session
	var invitation *sip.Message
	var contact string
	var send func([]byte)
	var readACK func() *sip.Message
	if delayed {
		session, _, contact = sessionClient(t, flow.endpoint, flow.service, flow.udp, flow.peer, iceSIPTestOptions(flow))
		invitation = sessionSendInvite(t, session, nil, flow.udp, flow.peer)
		send = func(wire []byte) { sessionUDPWrite(t, flow.peer, flow.udp.LocalAddr(), wire) }
		readACK = func() *sip.Message {
			_, ack := sessionUDPRequest(t, flow.peer, sip.MethodAck)
			return ack
		}
	} else {
		var peer sessionTCPPeer
		session, invitation, contact, peer = startICEOfferedCallerOnTCP(t, flow, offer)
		send = func(wire []byte) { peer.write(t, wire) }
		readACK = func() *sip.Message {
			wire, ack := peer.read(t, time.Now().Add(sessionTestWait))
			if ack.Method().Kind() != sip.MethodAck {
				t.Fatalf("ICE TCP answer acknowledgement = %q", wire)
			}
			return ack
		}
	}
	sessionState(t, flow.states, invite.Null, invite.Calling)
	const peerTag = "ice-peer"
	if !delayed {
		requireICESIPMessage(t, invitation, offer, false)
		progress := sessionResponse(invitation, 183, "Session Progress", peerTag, contact, string(answer))
		send(progress)
		sessionState(t, flow.states, invite.Calling, invite.Early)
		preview := sessionEvent(t, flow.media)
		if !preview.Preview || preview.Err != nil {
			t.Fatalf("ordinary provisional SDP was not an ICE media preview: %+v", preview)
		}
		requireDescription(t, preview.Local, offer)
		requireDescription(t, preview.Remote, answer)
		requireICESIPProfile(t, preview.Remote, true)
		final := sessionResponse(invitation, 200, "OK", peerTag, contact, string(answer))
		send(final)
		sessionState(t, flow.states, invite.Early, invite.Connecting)
	} else {
		sessionBody(t, invitation, "")
		final := sessionResponse(invitation, 200, "OK", peerTag, contact, string(offer))
		send(final)
		sessionState(t, flow.states, invite.Calling, invite.Connecting)
		received := sessionEvent(t, flow.offers)
		requireDescription(t, received.Description, offer)
		requireICESIPProfile(t, received.Description, false)
		if received.Dialog.RemoteTag != peerTag || received.CSeq != session.Info().CSeq {
			t.Fatalf("delayed ICE offer was attached to wrong INVITE dialog or CSeq: %+v", received)
		}
		received.Description.MediaDescriptions[0].Attributes = nil
		answerInput := pionDescription(t, answer)
		if err := session.SetAnswer(answerInput); err != nil {
			t.Fatal(err)
		}
		answerInput.ConnectionInformation.Address.Address = "2001:db8:20::999"
	}
	ack := readACK()
	sessionACKIdentity(t, ack, invitation, peerTag)
	if delayed {
		requireICESIPMessage(t, ack, answer, true)
	} else {
		sessionBody(t, ack, "")
	}
	sessionState(t, flow.states, invite.Connecting, invite.Confirmed)
	if delayed {
		requireICECommittedMedia(t, flow.media, answer, offer)
	}
	return session
}

func exerciseICECallee(t *testing.T, flow iceSIPTestFlow, delayed bool, offer, answer []byte) *invite.Session {
	t.Helper()
	results := sessionServerReceiver(t, flow.endpoint, flow.service, flow.udp.LocalAddr(), "", iceSIPTestOptions(flow))
	address := sessionPeerAddress(flow.peer).String()
	target, contact := "sip:callee@"+flow.udp.LocalAddr().String(), "sip:caller@"+address
	fields, body := sdpField, offer
	if delayed {
		fields, body = "", nil
	}
	initial := sessionWireInvite(target, contact, address, "UDP", fields, body)
	sessionUDPWrite(t, flow.peer, flow.udp.LocalAddr(), initial)
	session := sessionServer(t, results)
	if !delayed {
		received := sessionEvent(t, flow.offers)
		requireDescription(t, received.Description, offer)
		requireICESIPProfile(t, received.Description, false)
		if received.CSeq != sessionRequestSequence {
			t.Fatalf("incoming ICE offer CSeq = %d, want %d", received.CSeq, sessionRequestSequence)
		}
		received.Description.MediaDescriptions[1].Attributes = nil
		input := pionDescription(t, answer)
		if err := session.SetAnswer(input); err != nil {
			t.Fatal(err)
		}
		input.Attributes = nil
		sessionSendResponse(t, session, invite.Null, 183, "Session Progress", nil)
		_, progress := sessionUDPRead(t, flow.peer)
		if progress.StatusCode() != 183 {
			t.Fatalf("first ICE provisional = %d, want 183", progress.StatusCode())
		}
		requireICESIPMessage(t, progress, answer, true)
		sessionState(t, flow.states, invite.Null, invite.Incoming)
		sessionState(t, flow.states, invite.Incoming, invite.Early)
		sessionSendResponse(t, session, invite.Early, 200, "OK", nil)
	} else {
		sessionNoEvent(t, flow.offers)
		sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, offer))
	}

	_, final := sessionUDPRead(t, flow.peer)
	if final.StatusCode() != 200 {
		t.Fatalf("final ICE response = %d, want 200", final.StatusCode())
	}
	var ackAnswer string
	if delayed {
		requireICESIPMessage(t, final, offer, false)
		sessionState(t, flow.states, invite.Null, invite.Connecting)
		ackAnswer = string(answer)
	} else {
		requireICESIPMessage(t, final, answer, true)
		sessionState(t, flow.states, invite.Early, invite.Connecting)
	}
	sessionUDPWrite(t, flow.peer, flow.udp.LocalAddr(), sessionWireACK(target, address, "UDP", sessionHeader(final, "To"), sessionRequestSequence, ackAnswer))
	sessionState(t, flow.states, invite.Connecting, invite.Confirmed)
	if delayed {
		requireICECommittedMedia(t, flow.media, offer, answer)
	} else {
		requireICECommittedMedia(t, flow.media, answer, offer)
	}
	return session
}

func TestICEFullSDPCarriageAcrossSIPRolesAndOfferPlacement(t *testing.T) {
	for _, caller := range []bool{false, true} {
		for _, delayed := range []bool{false, true} {
			t.Run(fmt.Sprintf("caller=%t/delayed=%t", caller, delayed), func(t *testing.T) {
				endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 160 * time.Millisecond})
				flow := iceSIPTestFlow{
					endpoint: endpoint, service: service,
					states: make(chan invite.StateEvent, 16), offers: make(chan invite.OfferEvent, 8),
					media: make(chan invite.ExchangeResult, 8),
				}
				if !caller || delayed {
					flow.udp, flow.peer = sessionUDP(t, endpoint)
				}
				offer := marshalDescription(t, iceFullProfile(false))
				answer := marshalDescription(t, iceFullProfile(true))
				var session *invite.Session
				if caller {
					session = exerciseICECaller(t, flow, delayed, offer, answer)
				} else {
					session = exerciseICECallee(t, flow, delayed, offer, answer)
				}
				local, remote := session.Descriptions()
				var activeOffer, activeAnswer *sdp.SessionDescription
				localOffered := caller != delayed
				if localOffered {
					activeOffer, activeAnswer = local, remote
				} else {
					activeOffer, activeAnswer = remote, local
				}
				requireDescription(t, activeOffer, offer)
				requireDescription(t, activeAnswer, answer)
				requireICESIPProfile(t, activeOffer, false)
				requireICESIPProfile(t, activeAnswer, true)
				exchange, err := invite.InspectICEExchange(activeOffer, activeAnswer)
				if err != nil || len(exchange) != 2 || !exchange[0].Enabled() || !exchange[1].Enabled() {
					t.Fatalf("confirmed full ICE negotiation did not expose both active media sections: %v", err)
				}

				local.MediaDescriptions[0].MediaName.Port.Value = 9
				remote.MediaDescriptions[1].ConnectionInformation.Address.Address = "192.0.2.111"
				activeLocal, activeRemote := session.Descriptions()
				if localOffered {
					requireDescription(t, activeLocal, offer)
					requireDescription(t, activeRemote, answer)
				} else {
					requireDescription(t, activeLocal, answer)
					requireDescription(t, activeRemote, offer)
				}
				sessionNoEvent(t, flow.offers)
				sessionNoEvent(t, flow.states)
			})
		}
	}
}
