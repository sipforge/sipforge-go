package invite_test

import (
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestTrickleReinvite491RetryKeepsSubmittedWillingness(t *testing.T) {
	f, contact := establishTrickleReinvite(t, invite.SessionOptions{})
	key := f.session.Info().Dialog
	if err := f.session.SetRecvInfo([]string{"OriginalSet"}); err != nil {
		t.Fatal(err)
	}
	offer := pionDescription(t, []byte(reinviteChangedOffer))
	draft, err := f.session.PrepareReinvite(offer)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { draft.Release() }()
	for _, field := range []string{"Supported", "Require"} {
		row, _, err := sip.ParseHeaderValue([]byte(field), []byte(trickleICEOption))
		if err != nil {
			t.Fatal(err)
		}
		if err := draft.Message().AppendHeader(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.session.SendReinvite(t.Context(), draft, invite.ReinviteOptions{RetryOn491: true}); err != nil {
		t.Fatal(err)
	}
	draft = nil
	_, request := sessionUDPRequest(t, f.peer, sip.MethodInvite)
	requireTrickleRows(t, request, "OriginalSet")
	if err := f.session.SetRecvInfo([]string{"LaterChoice"}); err != nil {
		t.Fatal(err)
	}
	f.send(t, reliableResponse(request, 491, "", "", "Recv-Info: RefusedSet\r\n", ""))
	_, failureACK := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, failureACK, request, "trickle-peer")
	requireTrickleCommitted(t, f.session, []string{trickleICEOption}, []string{trickleICEOption})

	_, retry := sessionUDPReadUntil(t, f.peer, time.Now().Add(5*time.Second))
	if retry.Method().Kind() != sip.MethodInvite || sessionHeader(retry, "CSeq") == sessionHeader(request, "CSeq") {
		t.Fatal("glare retry did not issue a fresh re-INVITE")
	}
	requireTrickleRows(t, retry, "OriginalSet")
	if !reliableContains(retry, "Supported", trickleICEOption) || !reliableContains(retry, "Require", trickleICEOption) {
		t.Fatal("glare retry lost the submitted Trickle ICE options")
	}
	f.send(t, reliableResponse(retry, 200, "", contact, "Supported: trickle-ice\r\nRecv-Info: AcceptedSet\r\n", reinviteChangedAnswer))
	_, successACK := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, successACK, retry, "trickle-peer")
	requireReinviteSuccessfulMedia(t, f.media)
	requireTrickleCommitted(t, f.session, []string{"OriginalSet"}, []string{"AcceptedSet"})
	f.checkSession(t, key)
}
