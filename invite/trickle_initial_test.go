package invite_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestTrickleInitialForksRequireSIPOptionEvidenceAndKeepACK(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 250 * time.Millisecond})
	if err := service.EnableReliableProgress(); err != nil {
		t.Fatal(err)
	}
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		TrickleICE:  invite.TrickleICESupported,
		RecvInfo:    []string{trickleICEOption},
		Reliability: invite.ReliabilitySupported,
		OnState:     func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	initialOffer := pionDescription(t, []byte(fullDescription))
	initial := sessionSendInvite(t, session, initialOffer, transport, peer)
	requireTrickleRows(t, initial, trickleICEOption)
	sessionState(t, states, invite.Null, invite.Calling)

	const otherTag = "allow-only"
	const selectedTag = "advertised"
	answer := pionDescription(t, []byte(sessionAnswer))
	_, mixed := answer.Attribute("ice-options")
	if mixed {
		t.Fatal("baseline SDP already declares ICE options")
	}
	withTrickleSDP := strings.Replace(string(marshalDescription(t, answer)), "m=audio ", "a=ice-options:trickle\r\nm=audio ", 1)
	sessionUDPWrite(t, peer, transport.LocalAddr(), reliableResponse(initial, 183, otherTag, contact, "Allow: INVITE, INFO\r\n", withTrickleSDP))
	sessionState(t, states, invite.Calling, invite.Early)
	otherKey := session.Info().Dialog
	otherKey.RemoteTag = otherTag
	other, found := session.TrickleInfoFor(otherKey)
	if !found || other.PeerSupport != sipforge.CapabilityUnknown {
		t.Fatalf("Allow INFO and SDP ICE options implied SIP support: found=%t info=%+v", found, other)
	}
	requireTrickleSet(t, other.PeerRecvInfo, false)

	const rseq = 401
	selectedRows := "Supported: TRICKLE-ICE\r\nRecv-Info: trickle-ice, Weather;version=one\r\nRecv-Info: weather, Weather\r\n"
	progress := reliableResponse(initial, 183, selectedTag, contact, "Require: 100rel\r\nRSeq: 401\r\n"+selectedRows, "")
	sessionUDPWrite(t, peer, transport.LocalAddr(), progress)
	progressMessage := parseDescriptionMessage(t, progress)
	_, prack := readReliablePRACK(t, peer, initial, rseq, sessionHeader(progressMessage, "To"), contact)
	sessionState(t, states, invite.Early, invite.Early)
	sessionUDPWrite(t, peer, transport.LocalAddr(), reliableResponse(prack, 200, "", "", "", ""))
	selectedKey := otherKey
	selectedKey.RemoteTag = selectedTag
	selected, found := session.TrickleInfoFor(selectedKey)
	if !found || selected.PeerSupport != sipforge.CapabilitySupported || !selected.Consistent {
		t.Fatalf("selected early evidence: found=%t info=%+v", found, selected)
	}
	requireTrickleSet(t, selected.LocalRecvInfo, true, trickleICEOption)
	requireTrickleSet(t, selected.PeerRecvInfo, true, trickleICEOption, "Weather", "weather")
	selected.PeerRecvInfo.Packages[0] = "mutated-by-caller"
	selected.LocalRecvInfo.Packages[0] = "mutated-by-caller"
	fresh, _ := session.TrickleInfoFor(selectedKey)
	requireTrickleSet(t, fresh.LocalRecvInfo, true, trickleICEOption)
	requireTrickleSet(t, fresh.PeerRecvInfo, true, trickleICEOption, "Weather", "weather")
	unknown := selectedKey
	unknown.RemoteTag = "absent-branch"
	if info, found := session.TrickleInfoFor(unknown); found {
		t.Fatalf("unseen dialog inherited willingness: %+v", info)
	}

	missing := reliableResponse(initial, 200, selectedTag, contact, "Supported: trickle-ice\r\n", sessionAnswer)
	sessionUDPWrite(t, peer, transport.LocalAddr(), missing)
	sessionState(t, states, invite.Early, invite.Connecting)
	ackWire, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, initial, selectedTag)
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	committed := session.TrickleInfo()
	if session.Info().Dialog != selectedKey || committed.Consistent || committed.PeerSupport != sipforge.CapabilitySupported {
		t.Fatalf("mandatory missing Recv-Info did not invalidate selected exchange: key=%+v info=%+v", session.Info().Dialog, committed)
	}

	repaired := reliableResponse(initial, 200, selectedTag, contact, selectedRows, sessionAnswer)
	sessionUDPWrite(t, peer, transport.LocalAddr(), repaired)
	replayed, _ := sessionUDPRequest(t, peer, sip.MethodAck)
	if !bytes.Equal(ackWire, replayed) {
		t.Fatalf("alternate duplicate final changed ACK\nfirst %q\nrepeat %q", ackWire, replayed)
	}
	later := session.TrickleInfo()
	if later.Consistent || later.PeerSupport != committed.PeerSupport {
		t.Fatalf("duplicate response overwrote option or consistency: first %+v later %+v", committed, later)
	}
	requireTrickleSet(t, later.PeerRecvInfo, committed.PeerRecvInfo.Present, committed.PeerRecvInfo.Packages...)

	otherFinal := reliableResponse(initial, 200, otherTag, contact, "Recv-Info:\r\n", withTrickleSDP)
	sessionUDPWrite(t, peer, transport.LocalAddr(), otherFinal)
	_, otherACK := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, otherACK, initial, otherTag)
	_, bye := sessionUDPRequest(t, peer, sip.MethodBye)
	if info, found := session.TrickleInfoFor(otherKey); found {
		t.Fatalf("disposed fork still reports willingness: %+v", info)
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), reliableResponse(bye, 200, "", "", "", ""))
	sessionNoEvent(t, states)
}

func TestTrickleInitialReliableResponseKeepsIndependentWillingness(t *testing.T) {
	for _, tc := range []struct {
		name      string
		request   string
		desired   []string
		peer      bool
		packages  []string
		wantRows  []string
		wantLocal []string
	}{
		{name: "omitted request", desired: []string{"ReceiverOnly"}},
		{name: "withdrawal request and own package", request: "Recv-Info:\r\n", desired: []string{"ReceiverOnly"}, peer: true, wantRows: []string{"ReceiverOnly"}, wantLocal: []string{"ReceiverOnly"}},
		{name: "present request and no local willingness", request: "Recv-Info: trickle-ice;version=one\r\n", peer: true, packages: []string{trickleICEOption}, wantRows: []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prackCSeq = sessionRequestSequence + 1
			prackSent := make(chan struct{}, 2)
			f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 250 * time.Millisecond}, invite.SessionOptions{
				TrickleICE: invite.TrickleICESupported, RecvInfo: tc.desired, Reliability: invite.ReliabilitySupported,
				OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
					info := tx.Info()
					if info.Role == sipforge.TransactionServer && string(info.Method.Token()) == "PRACK" && info.CSeq == prackCSeq &&
						event.Kind == sipforge.TransactionTransmit && event.StatusCode == 200 {
						prackSent <- struct{}{}
					}
				},
			}, "Require: 100rel, trickle-ice\r\n"+tc.request, fullDescription)
			f.respond(t, 183, nil)
			first, provisional, sequence := f.readInitialProgress(t, 183, true)
			requireTrickleRows(t, provisional, tc.wantRows...)
			if err := f.session.SetRecvInfo([]string{"FutureOnly"}); err != nil {
				t.Fatal(err)
			}
			sessionState(t, f.states, invite.Null, invite.Incoming)
			sessionState(t, f.states, invite.Incoming, invite.Early)
			f.send(t, f.prack(prackCSeq, "trickle-matching-prack", reliableRAck(sequence, f.initial), ""))
			readPRACKFinal(t, f, prackCSeq, 200, first)
			sessionEvent(t, prackSent)
			f.respond(t, 200, pionDescription(t, []byte(sessionAnswer)))
			_, final, _ := f.readInitialProgress(t, 200, false)
			requireTrickleRows(t, final, tc.wantRows...)
			requireReinviteSDP(t, final, sessionAnswer)
			sessionState(t, f.states, invite.Early, invite.Connecting)
			f.ackInitial(t)
			sessionState(t, f.states, invite.Connecting, invite.Confirmed)
			info := f.session.TrickleInfo()
			if !info.Consistent || info.PeerSupport != sipforge.CapabilitySupported {
				t.Fatalf("server negotiated evidence = %+v", info)
			}
			requireTrickleSet(t, info.PeerRecvInfo, tc.peer, tc.packages...)
			requireTrickleSet(t, info.LocalRecvInfo, tc.peer, tc.wantLocal...)
		})
	}
}

func TestTrickleInitialOrdinaryResponseConsistentOrOmitted(t *testing.T) {
	for _, tc := range []struct {
		name     string
		request  string
		wantRows []string
	}{
		{name: "request announces willingness", request: "Recv-Info: PeerOnly\r\n", wantRows: []string{trickleICEOption}},
		{name: "request omits willingness"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 250 * time.Millisecond}, invite.SessionOptions{
				TrickleICE: invite.TrickleICESupported,
				RecvInfo:   []string{trickleICEOption},
			}, tc.request, fullDescription)
			f.respond(t, 183, nil)
			_, provisional, _ := f.readInitialProgress(t, 183, false)
			if _, _, present := provisional.FindHeaderByName([]byte("Recv-Info"), nil, 0); present || tc.wantRows == nil {
				requireTrickleRows(t, provisional, tc.wantRows...)
			}
			sessionState(t, f.states, invite.Null, invite.Incoming)
			sessionState(t, f.states, invite.Incoming, invite.Early)
			if err := f.session.SetRecvInfo([]string{"FutureOnly"}); err != nil {
				t.Fatal(err)
			}
			f.respond(t, 200, pionDescription(t, []byte(sessionAnswer)))
			_, final, _ := f.readInitialProgress(t, 200, false)
			requireTrickleRows(t, final, tc.wantRows...)
			sessionState(t, f.states, invite.Early, invite.Connecting)
			f.ackInitial(t)
			sessionState(t, f.states, invite.Connecting, invite.Confirmed)
		})
	}
}
