package invite_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestUpdateUsesReliableReinviteResponseTargetAfterFinalFailure(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, fullDescription, "")
	route := "<sip:stable-route@" + sessionPeerAddress(f.peer).String() + ";lr>"
	f.confirm(t, updateAllow+"Record-Route: "+route+"\r\n")
	out, err := f.session.PrepareReinvite(pionDescription(t, []byte(reinviteChangedOffer)))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendReinvite(t.Context(), out, invite.ReinviteOptions{}); err != nil {
		out.Release()
		t.Fatal(err)
	}
	_, request := sessionUDPRequest(t, f.peer, sip.MethodInvite)
	requireUpdateTarget(t, request, f.peerContact, route)
	unreliable := "sip:ignore-provisional@" + sessionPeerAddress(f.peer).String()
	wrongRoute := "<sip:wrong-route@" + sessionPeerAddress(f.peer).String() + ";lr>"
	f.send(t, reliableResponse(request, 183, "", unreliable, "Record-Route: "+wrongRoute+"\r\n", reinviteChangedAnswer))
	if preview := sessionEvent(t, f.media); !preview.Preview || preview.Err != nil {
		t.Fatalf("ordinary modification preview = %+v", preview)
	}
	draft, err := f.session.PrepareUpdate(nil)
	if err != nil {
		t.Fatal(err)
	}
	requireUpdateTarget(t, draft.Message(), f.peerContact, route)
	draft.Release()

	newTarget := "sip:admitted-provisional@" + sessionPeerAddress(f.peer).String()
	f.send(t, reliableResponse(request, 180, "", newTarget, "Require: 100rel\r\nRSeq: 350\r\nRecord-Route: "+wrongRoute+"\r\n", ""))
	_, prack := readReliablePRACK(t, f.peer, request, 350, f.remote, newTarget)
	requireUpdateTarget(t, prack, newTarget, route)
	f.send(t, sessionResponse(prack, 200, "OK", "", "", ""))
	f.requireEvent(t, "PRACK", sipforge.TransactionReceive, 200, 0)
	finalTarget := "sip:rejected-final@" + sessionPeerAddress(f.peer).String()
	f.send(t, sessionResponse(request, 488, "Not Acceptable Here", "", finalTarget, ""))
	_, failureACK := sessionUDPRequest(t, f.peer, sip.MethodAck)
	if sessionHeader(failureACK, "Via") != sessionHeader(request, "Via") {
		t.Fatal("negative final ACK did not match the INVITE transaction")
	}
	if result := sessionEvent(t, f.media); result.Err == nil {
		t.Fatalf("rejected modification reported successful media: %+v", result)
	}
	refresh := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
	requireUpdateTarget(t, refresh, newTarget, route)
	f.send(t, sessionResponse(refresh, 200, "OK", "", newTarget, ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)
	sessionNoEvent(t, f.media)
	sessionNoEvent(t, f.states)
}

func TestUpdateUsesAcceptedReinviteRequestTargetAfterFinalFailure(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 145 * time.Millisecond}, sipforge.TransactionClient, fullDescription, "")
	route := "<sip:stable-route@" + sessionPeerAddress(f.peer).String() + ";lr>"
	f.confirm(t, updateAllow+"Record-Route: "+route+"\r\n")
	const seq = 605
	newTarget := "sip:peer-proposed-refresh@" + sessionPeerAddress(f.peer).String()
	newRoute := "<sip:ignore-request-route@" + sessionPeerAddress(f.peer).String() + ";lr>"
	hdr := "Require: 100rel\r\nSupported: 100rel\r\nRecord-Route: " + newRoute + "\r\n"
	raw := f.request("INVITE", seq, "reliable-reinvite-before-488", newTarget, hdr, reinviteChangedAnswer)
	invitation := parseDescriptionMessage(t, raw)
	f.send(t, raw)
	f.requireOffer(t, reinviteChangedAnswer)
	f.readReply(t, 100, "605 INVITE")
	f.requireEvent(t, "INVITE", sipforge.TransactionTransmit, 100, seq)

	draft, err := f.session.PrepareReinviteResponse(180, "Ringing", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendReinviteResponse(t.Context(), draft); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	wire, progress := f.readReply(t, 180, "605 INVITE")
	rseq := requireReliableProgressField(t, progress, true)
	f.send(t, f.request("PRACK", seq+1, "reliable-reinvite-prack-before-488", "", "RAck: "+reliableRAck(rseq, invitation)+"\r\n", ""))
	f.readReply(t, 200, fmt.Sprintf("%d PRACK", seq+1), wire)
	f.requireEvent(t, "PRACK", sipforge.TransactionTransmit, 200, seq+1)

	draft, err = f.session.PrepareReinviteResponse(488, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendReinviteResponse(t.Context(), draft); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	f.readReply(t, 488, "605 INVITE")
	f.requireEvent(t, "INVITE", sipforge.TransactionTransmit, 488, seq)
	f.send(t, f.request("ACK", seq, "reliable-reinvite-before-488", "", "", ""))
	if event := f.requireEvent(t, "INVITE", sipforge.TransactionReceive, -1, seq); event.state != sipforge.TransactionConfirmed {
		t.Fatalf("failure ACK did not confirm the INVITE transaction: %+v", event)
	}
	refresh := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
	requireUpdateTarget(t, refresh, newTarget, route)
	f.send(t, sessionResponse(refresh, 200, "OK", "", newTarget, ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)
	sessionNoEvent(t, f.states)
}
