package invite_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func establishTrickleReinvite(t *testing.T, options invite.SessionOptions) (*reinviteFixture, string) {
	t.Helper()
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 300 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	f := &reinviteFixture{
		endpoint: endpoint, transport: transport, peer: peer,
		states: make(chan invite.StateEvent, 12), media: make(chan invite.ExchangeResult, 12),
		target: "sip:caller@" + transport.LocalAddr().String(),
	}
	options.TrickleICE = invite.TrickleICESupported
	willing := []string{trickleICEOption}
	options.RecvInfo = willing
	options.OnState = func(_ *invite.Session, event invite.StateEvent) { f.states <- event }
	options.OnExchange = func(_ *invite.Session, event invite.ExchangeResult) { f.media <- event }
	host, _, contact := sessionClient(t, endpoint, service, transport, peer, options)
	f.session = host
	// The options and an earlier prepared request have independent storage.
	willing[0] = "ChangedInputSlice"
	draft, err := host.PrepareInvite(pionDescription(t, []byte(fullDescription)))
	if err != nil {
		t.Fatal(err)
	}
	if err := host.SetRecvInfo([]string{}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	result, pending, err := host.SendInvite(t.Context(), draft, transport, sessionPeerAddress(peer), invite.ClientSendOptions{})
	if err != nil {
		draft.Release()
		t.Fatal(err)
	}
	if !pending && result.Err != nil {
		t.Fatal(result.Err)
	}
	_, f.start = sessionUDPRequest(t, peer, sip.MethodInvite)
	requireTrickleRows(t, f.start, trickleICEOption)
	sessionState(t, f.states, invite.Null, invite.Calling)
	f.send(t, reliableResponse(f.start, 200, "trickle-peer", contact, "Supported: trickle-ice\r\nRecv-Info: trickle-ice\r\n", sessionAnswer))
	sessionState(t, f.states, invite.Calling, invite.Connecting)
	_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, f.start, "trickle-peer")
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	initial := sessionEvent(t, f.media)
	if initial.Err != nil || initial.Preview || initial.Local == nil || initial.Remote == nil {
		t.Fatalf("initial exchange did not commit media: %+v", initial)
	}
	f.local, f.remote = sessionHeader(ack, "From"), sessionHeader(ack, "To")
	f.dialog = sessionHeader(f.start, "Call-ID")
	requireTrickleCommitted(t, f.session, []string{trickleICEOption}, []string{trickleICEOption})
	return f, contact
}

func requireTrickleCommitted(t *testing.T, session *invite.Session, local, peer []string) {
	t.Helper()
	info := session.TrickleInfo()
	if !info.Consistent || info.PeerSupport != sipforge.CapabilitySupported || info.Policy != invite.TrickleICESupported {
		t.Fatalf("committed option evidence = %+v", info)
	}
	requireTrickleSet(t, info.LocalRecvInfo, true, local...)
	requireTrickleSet(t, info.PeerRecvInfo, true, peer...)
}

func TestTrickleReinviteOutgoingFailureRollbackSuccessWithdrawalAndOmission(t *testing.T) {
	f, contact := establishTrickleReinvite(t, invite.SessionOptions{})
	key := f.session.Info().Dialog
	for _, tc := range []struct {
		name        string
		code        int
		fields      string
		wantRequest []string
		wantLocal   []string
		wantPeer    []string
	}{
		{name: "failure rolls back", code: 488, fields: "Recv-Info: FailureOnly\r\n", wantRequest: []string{""}, wantLocal: []string{trickleICEOption}, wantPeer: []string{trickleICEOption}},
		{name: "success applies directional changes", code: 200, fields: "Recv-Info: PeerOnly\r\n", wantRequest: []string{""}, wantPeer: []string{"PeerOnly"}},
		{name: "omission preserves prior commitment", code: 200, wantPeer: []string{"PeerOnly"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.wantRequest == nil {
				if err := f.session.SetRecvInfo(nil); err != nil {
					t.Fatal(err)
				}
			}
			request := f.outgoing(t, pionDescription(t, []byte(reinviteChangedOffer)), invite.ReinviteOptions{})
			requireTrickleRows(t, request, tc.wantRequest...)
			body := ""
			if tc.code == 200 {
				body = reinviteChangedAnswer
			}
			f.send(t, reliableResponse(request, tc.code, "", contact, tc.fields, body))
			_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
			sessionACKIdentity(t, ack, request, "trickle-peer")
			if (sessionHeader(ack, "Via") == sessionHeader(request, "Via")) != (tc.code != 200) {
				t.Fatalf("ACK transaction branch unexpected for final %d", tc.code)
			}
			result := sessionEvent(t, f.media)
			if result.Preview || (result.Err == nil) != (tc.code == 200) {
				t.Fatalf("final %d exchange result = %+v", tc.code, result)
			}
			requireTrickleCommitted(t, f.session, tc.wantLocal, tc.wantPeer)
			f.checkSession(t, key)
		})
	}
}

func TestTrickleReinviteIncomingFailureRollbackSuccessWithdrawalAndOmission(t *testing.T) {
	const first = sessionRequestSequence + 20
	controls := make(chan invite.ReinviteEvent, 4)
	transmit, acks := make(chan uint32, 12), make(chan uint32, 12)
	f, _ := establishTrickleReinvite(t, invite.SessionOptions{
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			controls <- event
			return invite.ReinviteManual
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			info := tx.Info()
			if info.Role != sipforge.TransactionServer || info.CSeq < first || info.Method.Kind() != sip.MethodInvite {
				return
			}
			if event.Kind == sipforge.TransactionTransmit && event.StatusCode >= 200 {
				transmit <- info.CSeq
			}
			if isReinviteAcceptedACK(tx, event, info.CSeq) || event.State == sipforge.TransactionConfirmed {
				acks <- info.CSeq
			}
		},
	})
	key := f.session.Info().Dialog
	if err := f.session.SetRecvInfo([]string{"LocalOnly"}); err != nil {
		t.Fatal(err)
	}
	for index, tc := range []struct {
		name      string
		code      int
		fields    string
		wantReply []string
		wantLocal []string
		wantPeer  []string
	}{
		{name: "failure rolls back", code: 488, fields: "Recv-Info: FailureOnly\r\n", wantLocal: []string{trickleICEOption}, wantPeer: []string{trickleICEOption}},
		{name: "success commits peer withdrawal", code: 200, fields: "Recv-Info:\r\n", wantReply: []string{"LocalOnly"}, wantLocal: []string{"LocalOnly"}},
		{name: "omission preserves prior commitment", code: 200, wantLocal: []string{"LocalOnly"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sequence := first + index
			requestBranch := fmt.Sprintf("trickle-inbound-%d", sequence)
			f.send(t, f.request("INVITE", requestBranch, sequence, tc.fields+sdpField, []byte(reinviteChangedOffer)))
			if event := sessionEvent(t, controls); event.CSeq != uint32(sequence) || event.Request == nil || event.Request.Method().Kind() != sip.MethodInvite {
				t.Fatalf("incoming re-INVITE control = %+v", event)
			}
			if tc.code == 200 {
				f.answer(t, tc.code, sip.DefaultReasonPhrase(tc.code), pionDescription(t, []byte(reinviteChangedAnswer)))
			} else {
				f.answer(t, tc.code, sip.DefaultReasonPhrase(tc.code), nil)
			}
			_, response := f.response(t, sequence, tc.code)
			requireTrickleRows(t, response, tc.wantReply...)
			if got := sessionEvent(t, transmit); got != uint32(sequence) {
				t.Fatalf("transmitted final CSeq = %d, want %d", got, sequence)
			}
			ackBranch := fmt.Sprintf("trickle-success-ack-%d", sequence)
			if tc.code != 200 {
				ackBranch = requestBranch
			}
			f.send(t, f.request("ACK", ackBranch, sequence, "", nil))
			if got := sessionEvent(t, acks); got != uint32(sequence) {
				t.Fatalf("acknowledged final CSeq = %d, want %d", got, sequence)
			}
			if tc.code == 200 {
				requireReinviteSuccessfulMedia(t, f.media)
			}
			requireTrickleCommitted(t, f.session, tc.wantLocal, tc.wantPeer)
			f.checkSession(t, key)
		})
	}
}

func TestTrickleReinviteRejectsCombinedUnsupportedOptions(t *testing.T) {
	const sequence = sessionRequestSequence + 20
	controls := make(chan invite.ReinviteEvent, 2)
	rejected, acknowledged := make(chan struct{}, 2), make(chan struct{}, 2)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 300 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			controls <- event
			return invite.ReinviteManual
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if info := tx.Info(); info.Role != sipforge.TransactionServer || info.CSeq != sequence || info.Method.Kind() != sip.MethodInvite {
				return
			}
			if event.Kind == sipforge.TransactionTransmit && event.StatusCode == 420 {
				rejected <- struct{}{}
			}
			if event.State == sipforge.TransactionConfirmed {
				acknowledged <- struct{}{}
			}
		},
	})
	key := f.session.Info().Dialog
	const branch = "trickle-combined-unavailable-options"
	f.send(t, f.request("INVITE", branch, sequence, "Require: trickle-ice, timer\r\nRequire: 100rel\r\n", nil))
	_, response := f.response(t, sequence, 420)
	unsupported := sessionVerifyFieldValues(response, "Unsupported")
	slices.Sort(unsupported)
	if !slices.Equal(unsupported, []string{"100rel", "timer", trickleICEOption}) {
		t.Fatalf("Unsupported = %q, want all three unavailable required options", unsupported)
	}
	sessionEvent(t, rejected)
	f.send(t, f.request("ACK", branch, sequence, "", nil))
	sessionEvent(t, acknowledged)
	sessionNoEvent(t, controls)
	sessionNoEvent(t, f.media)
	f.checkSession(t, key)
}
