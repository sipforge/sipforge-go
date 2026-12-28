package invite_test

import (
	"errors"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestUpdatePendingEarlyForkSettlesBesideSelectedFork(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, fullDescription, "")
	f.send(t, reliableResponse(f.initial, 183, "update-peer", f.peerContact, updateAllow, sessionAnswer))
	sessionState(t, f.states, invite.Calling, invite.Early)
	if preview := sessionEvent(t, f.media); !preview.Preview || preview.Err != nil {
		t.Fatalf("previous early fork preview = %+v", preview)
	}
	previous := f.sendUpdate(t, nil, "", invite.UpdateOptions{})

	const nextTag = "update-selected"
	nextTarget := "sip:selected-fork@" + sessionPeerAddress(f.peer).String()
	f.send(t, reliableResponse(f.initial, 200, nextTag, nextTarget, updateAllow, reinviteChangedAnswer))
	sessionState(t, f.states, invite.Early, invite.Connecting)
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, f.initial, nextTag)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	f.requireMedia(t)

	offer := pionDescription(t, []byte(reinviteChangedOffer))
	selected := f.sendUpdate(t, offer, "", invite.UpdateOptions{})
	requireUpdateTarget(t, selected, nextTarget, "")
	f.send(t, sessionResponse(previous, 481, sip.DefaultReasonPhrase(481), "", "", ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 481, 0)
	_, bye := sessionUDPRequest(t, f.peer, sip.MethodBye)
	if got := sessionHeader(bye, "To"); got != f.remote {
		t.Fatalf("UPDATE loss BYE To = %q, want previous early dialog %q", got, f.remote)
	}
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))

	f.send(t, sessionResponse(selected, 200, "OK", "", nextTarget, reinviteChangedAnswer))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	f.requireMedia(t)
	checkUpdateDescriptions(t, f.session, reinviteChangedOffer, reinviteChangedAnswer)
	if info := f.session.Info(); info.State != invite.Confirmed || info.Dialog.RemoteTag != nextTag {
		t.Fatalf("previous UPDATE affected the selected fork: %+v", info)
	}
	sessionNoEvent(t, f.states)
}

func TestUpdateOfferExclusionWithOutboundOfferlessReinvite(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, fullDescription, "")
	f.confirm(t, updateAllow)
	offer := pionDescription(t, []byte(reinviteChangedOffer))
	reinviteDraft, err := f.session.PrepareReinvite(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { reinviteDraft.Release() }()
	offered := f.sendUpdate(t, offer, "", invite.UpdateOptions{})
	if out, err := f.session.PrepareReinvite(nil); !errors.Is(err, sipforge.ErrDialogState) {
		out.Release()
		t.Fatalf("PrepareReinvite during an UPDATE offer = %v, want dialog-state error", err)
	}
	if err := f.session.SendReinvite(t.Context(), reinviteDraft, invite.ReinviteOptions{}); !errors.Is(err, sipforge.ErrDialogState) {
		t.Fatalf("SendReinvite during an UPDATE offer = %v, want dialog-state error", err)
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	f.send(t, sessionResponse(offered, 488, sip.DefaultReasonPhrase(488), "", "", ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 488, 0)
	if result := sessionEvent(t, f.media); result.Err == nil {
		t.Fatalf("refused UPDATE outcome = %+v", result)
	}

	if err := f.session.SendReinvite(t.Context(), reinviteDraft, invite.ReinviteOptions{}); err != nil {
		t.Fatal(err)
	}
	reinviteDraft = nil
	_, modification := sessionUDPRequest(t, f.peer, sip.MethodInvite)
	sessionBody(t, modification, "")
	if !reliableContains(modification, "Allow", updateMethod) {
		t.Fatal("enabled client omitted UPDATE from re-INVITE Allow")
	}
	requireUpdateBlocked(t, f.session, offer)
	bodyless := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
	sessionBody(t, bodyless, "")
	f.send(t, sessionResponse(bodyless, 200, "OK", "", f.peerContact, ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	sessionNoEvent(t, f.media)

	f.send(t, sessionResponse(modification, 488, sip.DefaultReasonPhrase(488), "", "", ""))
	sessionUDPRequest(t, f.peer, sip.MethodAck)
	f.requireEvent(t, "INVITE", sipforge.TransactionReceive, 488, 0)
	checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)
	sessionNoEvent(t, f.states)
}
