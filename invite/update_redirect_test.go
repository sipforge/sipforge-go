package invite_test

import (
	"errors"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestUpdatePendingEarlyRedirectDoesNotBlockSuccessor(t *testing.T) {
	prepareResult := make(chan error, 1)
	f := openUpdatePeerConfigured(t, sipforge.TransactionTimers{T1: 300 * time.Millisecond},
		sipforge.TransactionClient, fullDescription, "", invite.UpdateManual,
		func(session *invite.Session, _ invite.RedirectEvent) invite.RedirectAction {
			out, err := session.PrepareUpdate(nil)
			out.Release()
			prepareResult <- err
			return invite.RedirectFollow
		})
	f.send(t, reliableResponse(f.initial, 183, "update-peer", f.peerContact, updateAllow, sessionAnswer))
	sessionState(t, f.states, invite.Calling, invite.Early)
	if preview := sessionEvent(t, f.media); !preview.Preview || preview.Err != nil {
		t.Fatalf("original early preview = %+v", preview)
	}
	previous := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
	nextPeer := redirectRawPeer(t)
	nextTarget := "sip:redirected-update@" + sessionPeerAddress(nextPeer).String()
	f.send(t, redirectResponse(f.initial, "update-peer", redirectContact(nextTarget, "")))
	redirectReadACK(t, f.peer, f.initial, "update-peer")
	if err := sessionEvent(t, prepareResult); !errors.Is(err, sipforge.ErrDialogState) {
		t.Fatalf("PrepareUpdate during redirect decision = %v", err)
	}
	_, redirected := sessionUDPRequest(t, nextPeer, sip.MethodInvite)
	requireUpdateTarget(t, redirected, nextTarget, "")
	const nextTag = "update-after-redirect"
	sessionUDPWrite(t, nextPeer, f.transport.LocalAddr(), reliableResponse(redirected, 200, nextTag, nextTarget, updateAllow, sessionAnswer))
	redirectState(t, f.states, invite.Connecting)
	_, ack := sessionUDPRequest(t, nextPeer, sip.MethodAck)
	sessionACKIdentity(t, ack, redirected, nextTag)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	f.requireMedia(t)

	out, err := f.session.PrepareUpdate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendUpdate(t.Context(), out, invite.UpdateOptions{}); err != nil {
		out.Release()
		t.Fatal(err)
	}
	_, selected := sessionUDPRead(t, nextPeer)
	if string(selected.Method().Token()) != updateMethod {
		t.Fatalf("successor wire method = %s", selected.Method().Token())
	}
	requireUpdateTarget(t, selected, nextTarget, "")
	f.send(t, sessionResponse(previous, 481, sip.DefaultReasonPhrase(481), "", "", ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 481, 0)
	sessionUDPWrite(t, nextPeer, f.transport.LocalAddr(), sessionResponse(selected, 200, "OK", "", nextTarget, ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	if info := f.session.Info(); info.State != invite.Confirmed || info.Dialog.RemoteTag != nextTag {
		t.Fatalf("old UPDATE affected redirected dialog: %+v", info)
	}
	sessionNoEvent(t, f.states)
}
