package invite_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	tricklePeerTag    = "trickle-info-peer"
	trickleInfoFields = "Info-Package: trickle-ice\r\nContent-Type: application/trickle-ice-sdpfrag\r\nContent-Disposition: Info-Package\r\n"
	trickleInviteCaps = "Supported: trickle-ice\r\nRecv-Info: trickle-ice\r\n"
	trickleLocalA     = "a0 1 UDP 2130706431 192.0.2.10 41000 typ host"
	trickleLocalB     = "a1 1 UDP 2130706429 192.0.2.11 41001 typ host"
	trickleLocalC     = "a2 1 UDP 2130706428 192.0.2.12 41002 typ host"
	trickleLocalD     = "a3 1 UDP 2130706427 192.0.2.13 41003 typ host"
	tricklePeerA      = "r0 1 UDP 2130706431 198.51.100.10 42000 typ host"
	tricklePeerB      = "r1 1 UDP 2130706429 198.51.100.11 42001 typ host"
	tricklePeerC      = "r2 1 UDP 2130706428 198.51.100.12 42002 typ host"
	tricklePeerD      = "r3 1 UDP 2130706427 198.51.100.13 42003 typ host"
)

func trickleWireSDP(t *testing.T, answer, video, withCandidate bool) *sdp.SessionDescription {
	t.Helper()
	origin, username, ufrag, pwd, candidate := "192.0.2.10", "caller", iceOfferUfrag, iceOfferPwd, trickleLocalA
	id, version, port := uint64(1931), uint64(10), 41000
	if answer {
		origin, username, ufrag, pwd, candidate = "198.51.100.10", "callee", iceAnswerUfrag, iceAnswerPwd, tricklePeerA
		id, version, port = 1932, 20, 42000
	}
	base := &sdp.SessionDescription{
		Origin:      sdp.Origin{Username: username, SessionID: id, SessionVersion: version, NetworkType: "IN", AddressType: "IP4", UnicastAddress: origin},
		SessionName: "-", ConnectionInformation: iceFixtureConnection(origin, "IP4"),
		TimeDescriptions: []sdp.TimeDescription{{Timing: sdp.Timing{}}},
		Attributes:       []sdp.Attribute{{Key: "ice-ufrag", Value: ufrag}, {Key: "ice-pwd", Value: pwd}},
		MediaDescriptions: []*sdp.MediaDescription{{
			MediaName:  sdp.MediaName{Media: "audio", Port: sdp.RangedPort{Value: port}, Protos: []string{"RTP", "AVP"}, Formats: []string{"0"}},
			Attributes: []sdp.Attribute{{Key: "mid", Value: "a"}, {Key: "rtpmap", Value: "0 PCMU/8000"}},
		}},
	}
	if video {
		base.MediaDescriptions = append(base.MediaDescriptions, &sdp.MediaDescription{
			MediaName:  sdp.MediaName{Media: "video", Port: sdp.RangedPort{Value: port + 10}, Protos: []string{"RTP", "AVP"}, Formats: []string{"96"}},
			Attributes: []sdp.Attribute{{Key: "mid", Value: "v"}, {Key: "rtpmap", Value: "96 H264/90000"}},
		})
	}
	if withCandidate {
		for _, media := range base.MediaDescriptions {
			media.Attributes = append(media.Attributes, sdp.Attribute{Key: "candidate", Value: candidate})
		}
	}
	prepared, err := invite.PrepareTrickleICE(base, invite.TrickleICEFull)
	if err != nil {
		t.Fatal(err)
	}
	return prepared
}

type trickleInfoFixture struct {
	*reinviteFixture
	contact string
	offer   *sdp.SessionDescription
	answer  *sdp.SessionDescription
	clock   *timerTestClock
}

func startTrickleInfoClient(t *testing.T, options invite.SessionOptions, video, candidates bool) *trickleInfoFixture {
	t.Helper()
	ep, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 230 * time.Millisecond})
	if err := service.AdvertiseTrickleICE(); err != nil {
		t.Fatal(err)
	}
	if options.Reliability != invite.ReliabilityDisabled {
		if err := service.EnableReliableProgress(); err != nil {
			t.Fatal(err)
		}
	}
	f := &trickleInfoFixture{
		reinviteFixture: &reinviteFixture{endpoint: ep, states: make(chan invite.StateEvent, 16), media: make(chan invite.ExchangeResult, 16)},
		offer:           trickleWireSDP(t, false, video, candidates), answer: trickleWireSDP(t, true, video, candidates),
	}
	if options.SessionTimer.Policy != invite.SessionTimerDisabled {
		if err := service.EnableSessionTimers(); err != nil {
			t.Fatal(err)
		}
		f.clock = newTimerTestClock()
		invite.SetSessionTimerClockForTest(service, f.clock.getNow, f.clock.after)
	}
	f.transport, f.peer = sessionUDP(t, ep)
	options.TrickleICE = invite.TrickleICESupported
	options.OnState = func(_ *invite.Session, event invite.StateEvent) { f.states <- event }
	options.OnExchange = func(_ *invite.Session, event invite.ExchangeResult) { f.media <- event }
	f.session, _, f.contact = sessionClient(t, ep, service, f.transport, f.peer, options)
	f.target = "sip:caller@" + f.transport.LocalAddr().String()
	f.start = sessionSendInvite(t, f.session, f.offer, f.transport, f.peer)
	f.dialog, f.local = sessionHeader(f.start, "Call-ID"), sessionHeader(f.start, "From")
	sessionState(t, f.states, invite.Null, invite.Calling)
	return f
}

func (f *trickleInfoFixture) confirm(t *testing.T, fields string) sipforge.DialogKey {
	t.Helper()
	f.send(t, reliableResponse(f.start, 200, tricklePeerTag, f.contact, fields, string(marshalDescription(t, f.answer))))
	sessionState(t, f.states, invite.Calling, invite.Connecting)
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, f.start, tricklePeerTag)
	f.remote = sessionHeader(ack, "To")
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	requireReinviteSuccessfulMedia(t, f.media)
	return f.session.Info().Dialog
}

func requireTrickleEnvelope(t *testing.T, request *sip.Message) []byte {
	t.Helper()
	if got := sessionVerifyFieldValues(request, "Info-Package"); !slices.Equal(got, []string{trickleICEOption}) {
		t.Fatalf("INFO package rows = %q", got)
	}
	if !strings.EqualFold(sessionHeader(request, "Content-Type"), "application/trickle-ice-sdpfrag") ||
		!strings.EqualFold(sessionHeader(request, "Content-Disposition"), "Info-Package") || request.Body() == nil {
		t.Fatalf("INFO MIME type %q, disposition %q, body %v", sessionHeader(request, "Content-Type"), sessionHeader(request, "Content-Disposition"), request.Body())
	}
	requireTrickleRows(t, request)
	return request.Body().Bytes()
}

func trickleRawFragment(ufrag, password, mid string, candidates []string, end bool) []byte {
	var wire strings.Builder
	wire.WriteString("a=ice-ufrag:" + ufrag + "\r\na=ice-pwd:" + password + "\r\n")
	wire.WriteString("m=audio 9 RTP/AVP 0\r\na=mid:" + mid + "\r\n")
	for _, candidate := range candidates {
		wire.WriteString("a=candidate:" + candidate + "\r\n")
	}
	if end {
		wire.WriteString("a=end-of-candidates\r\n")
	}
	return []byte(wire.String())
}

func startTrickleInfoServer(t *testing.T, timers sipforge.TransactionTimers, options invite.SessionOptions, fields, body string) *reliableProgressServer {
	t.Helper()
	endpoint, service := sessionEndpoint(t, timers)
	if err := service.AdvertiseTrickleICE(); err != nil {
		t.Fatal(err)
	}
	if options.Reliability != invite.ReliabilityDisabled {
		if err := service.EnableReliableProgress(); err != nil {
			t.Fatal(err)
		}
	}
	transport, peer := sessionUDP(t, endpoint)
	f := &reliableProgressServer{
		transport: transport, peer: peer,
		target: "sip:callee@" + transport.LocalAddr().String(), peerContact: "sip:caller@" + sessionPeerAddress(peer).String(),
		states: make(chan invite.StateEvent, 16), media: make(chan invite.ExchangeResult, 16),
	}
	options.TrickleICE = invite.TrickleICESupported
	options.RecvInfo = []string{trickleICEOption}
	options.OnState = func(_ *invite.Session, event invite.StateEvent) { f.states <- event }
	options.OnExchange = func(_ *invite.Session, event invite.ExchangeResult) { f.media <- event }
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", options)
	if body != "" {
		fields += sdpField
	}
	initial := sessionWireInvite(f.target, f.peerContact, sessionPeerAddress(peer).String(), "UDP", fields, []byte(body))
	f.initial = parseDescriptionMessage(t, initial)
	f.send(t, initial)
	f.session = sessionServer(t, results)
	return f
}

func trickleServerDialog(f *reliableProgressServer) *reinviteFixture {
	return &reinviteFixture{
		transport: f.transport, peer: f.peer, session: f.session, target: f.target,
		local: f.local, remote: sessionHeader(f.initial, "From"), dialog: sessionHeader(f.initial, "Call-ID"),
	}
}
