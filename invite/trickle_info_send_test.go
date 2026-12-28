package invite_test

import (
	"slices"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func localTrickleAdditions(candidates ...string) invite.TrickleFragment {
	return invite.TrickleFragment{
		Credentials: invite.ICECredentials{UsernameFragment: iceOfferUfrag, Password: iceOfferPwd},
		Media:       []invite.TrickleMediaFragment{{MID: "a", Candidates: candidates}},
	}
}

func requireOutgoingTrickleCandidates(t *testing.T, request *sip.Message, candidates ...string) {
	t.Helper()
	fragment, err := invite.ParseTrickleFragment(requireTrickleEnvelope(t, request))
	if err != nil {
		t.Fatal(err)
	}
	if len(fragment.Media) != 1 || fragment.Media[0].MID != "a" || !slices.Equal(fragment.Media[0].Candidates, candidates) {
		t.Fatalf("cumulative INFO = %+v, want audio a and %q", fragment, candidates)
	}
}

func TestTrickleInfoSerializesPendingUDPReportsAndIncludesThemInScheduledSDP(t *testing.T) {
	finished := make(chan uint32, 4)
	f := startTrickleInfoClient(t, invite.SessionOptions{
		RecvInfo:     []string{trickleICEOption},
		SessionTimer: ninetySecondTimer(invite.SessionTimerRequired),
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if info := tx.Info(); string(info.Method.Token()) == "INFO" && info.Role == sipforge.TransactionClient &&
				event.Kind == sipforge.TransactionReceive && event.StatusCode == 200 {
				finished <- info.CSeq
			}
		},
	}, false, true)
	fields := "Supported: trickle-ice, timer\r\nRecv-Info: trickle-ice\r\nSession-Expires: 90;refresher=uac\r\n"
	key := f.confirm(t, fields)
	if err := f.session.QueueTrickle(t.Context(), key, localTrickleAdditions(trickleLocalB)); err != nil {
		t.Fatal(err)
	}
	_, first := readInfoRequest(t, f.reinviteFixture)
	requireOutgoingTrickleCandidates(t, first, trickleLocalA, trickleLocalB)

	for _, candidate := range []string{trickleLocalC, trickleLocalD} {
		if err := f.session.QueueTrickle(t.Context(), key, localTrickleAdditions(candidate)); err != nil {
			t.Fatal(err)
		}
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	differentContact := "sip:ignored-info-contact@" + sessionPeerAddress(f.peer).String()
	f.send(t, reliableResponse(first, 200, "", differentContact, "", ""))
	if got := sessionEvent(t, finished); got != infoCSeq(t, first) {
		t.Fatalf("first INFO completion CSeq = %d", got)
	}
	_, second := readInfoRequest(t, f.reinviteFixture)
	requireOutgoingTrickleCandidates(t, second, trickleLocalA, trickleLocalB, trickleLocalC, trickleLocalD)
	if infoRequestTarget(t, second) != infoRequestTarget(t, first) || infoCSeq(t, second) <= infoCSeq(t, first) ||
		sessionHeader(second, "Via") == sessionHeader(first, "Via") {
		t.Fatal("next INFO did not use a new transaction on the unchanged target")
	}
	f.send(t, reliableResponse(second, 200, "", "", "", ""))
	if got := sessionEvent(t, finished); got != infoCSeq(t, second) {
		t.Fatalf("second INFO completion CSeq = %d", got)
	}

	f.clock.advanceNext(t)
	_, refresh := sessionUDPRequest(t, f.peer, sip.MethodInvite)
	requireSessionTimerFields(t, refresh, "90", "90", "uac")
	if refresh.Body() == nil || infoRequestTarget(t, refresh) != infoRequestTarget(t, first) {
		t.Fatal("scheduled re-INVITE has no SDP or changed its dialog target")
	}
	full := pionDescription(t, refresh.Body().Bytes())
	expected := pionDescription(t, marshalDescription(t, f.offer))
	expected.Origin.SessionVersion++
	iceMediaAttributes(expected.MediaDescriptions[0], "", "", []string{trickleLocalB, trickleLocalC, trickleLocalD}, false)
	requireDescription(t, full, marshalDescription(t, expected))

	f.send(t, reliableResponse(refresh, 200, "", f.contact, fields, string(marshalDescription(t, f.answer))))
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, refresh, tricklePeerTag)
	requireReinviteSuccessfulMedia(t, f.media)
	f.checkSession(t, key)
}
