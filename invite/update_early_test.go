package invite_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestUpdateEarlyCallerWaitsForPRACKAndKeepsNewMediaThroughFinal(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, fullDescription, "")
	earlyRoute := "<sip:early-route@" + sessionPeerAddress(f.peer).String() + ";lr>"
	earlyFields := updateAllow + "Supported: 100rel\r\nRecord-Route: " + earlyRoute + "\r\n"
	f.send(t, reliableResponse(f.initial, 183, "update-peer", f.peerContact, earlyFields, sessionAnswer))
	sessionState(t, f.states, invite.Calling, invite.Early)
	if preview := sessionEvent(t, f.media); !preview.Preview || preview.Err != nil {
		t.Fatalf("ordinary preview = %+v", preview)
	}
	dialog := f.session.Dialog()
	defer dialog.Release()
	if got := dialog.RemoteCapability(sip.HeaderAllow, []byte(updateMethod)); got != sipforge.CapabilitySupported {
		t.Fatalf("early peer UPDATE support = %v", got)
	}
	offer := pionDescription(t, []byte(reinviteChangedOffer))
	requireUpdateBlocked(t, f.session, offer)

	f.send(t, reliableResponse(f.initial, 183, "update-peer", f.peerContact, earlyFields+"Require: 100rel\r\nRSeq: 300\r\n", sessionAnswer))
	_, prack := readReliablePRACK(t, f.peer, f.initial, 300, f.remote, f.peerContact)
	sessionBody(t, prack, "")
	requireUpdateBlocked(t, f.session, offer)
	bad := sessionResponse(prack, 200, "OK", "", "", "")
	bad = []byte(strings.Replace(string(bad), "Via: "+sessionHeader(prack, "Via"), "Via: SIP/2.0/UDP 127.0.0.1:5060;branch=z9hG4bK-unmatched-prack", 1))
	f.send(t, bad)
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	requireUpdateBlocked(t, f.session, offer)
	f.send(t, sessionResponse(prack, 200, "OK", "", "", ""))
	f.requireEvent(t, "PRACK", sipforge.TransactionReceive, 200, 0)
	f.requireMedia(t)

	request := f.sendUpdate(t, offer, "", invite.UpdateOptions{})
	requireReinviteSDP(t, request, reinviteChangedOffer)
	requireUpdateTarget(t, request, f.peerContact, earlyRoute)
	newTarget := "sip:early-refresh@" + sessionPeerAddress(f.peer).String()
	wrongRoute := "<sip:ignore-route@" + sessionPeerAddress(f.peer).String() + ";lr>"
	f.send(t, reliableResponse(request, 200, "", newTarget, "Record-Route: "+wrongRoute+"\r\n", reinviteChangedAnswer))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	f.requireMedia(t)
	checkUpdateDescriptions(t, f.session, reinviteChangedOffer, reinviteChangedAnswer)
	if f.session.Info().State != invite.Early {
		t.Fatalf("UPDATE confirmed an early dialog: %+v", f.session.Info())
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	bodyless := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
	requireUpdateTarget(t, bodyless, newTarget, earlyRoute)
	f.send(t, sessionResponse(bodyless, 200, "OK", "", newTarget, ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	sessionNoEvent(t, f.media)
	sessionNoEvent(t, f.states)

	confirmedRoute := "<sip:confirmed-route@" + sessionPeerAddress(f.peer).String() + ";lr>"
	finalFields := updateAllow + "Record-Route: " + confirmedRoute + "\r\n"
	f.send(t, reliableResponse(f.initial, 200, "update-peer", newTarget, finalFields, sessionAnswer))
	sessionState(t, f.states, invite.Early, invite.Connecting)
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, f.initial, "update-peer")
	sessionBody(t, ack, "")
	requireUpdateTarget(t, ack, newTarget, confirmedRoute)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	checkUpdateDescriptions(t, f.session, reinviteChangedOffer, reinviteChangedAnswer)
	sessionNoEvent(t, f.media)
}

func TestUpdateEarlyCalleeWaitsForPRACKAndAdvertisesRefreshedContact(t *testing.T) {
	fields := updateAllow + "Supported: 100rel\r\nRequire: 100rel\r\n"
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionServer, fullDescription, fields)
	sessionSendResponse(t, f.session, invite.Null, 183, "Session Progress", pionDescription(t, []byte(sessionAnswer)))
	wire, progress := f.readReply(t, 183, sessionHeader(f.initial, "CSeq"))
	rseq := requireReliableProgressField(t, progress, true)
	f.local = sessionHeader(progress, "To")
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)

	// Keep the callee's origin and media direction. The caller accepts the
	// same audio payload and keeps the rejected video stream disabled.
	offer := reinviteChangedAnswer
	answer := strings.NewReplacer(
		"49172 RTP/AVP 0 8", "49172 RTP/AVP 0",
		"a=rtpmap:8 PCMA/8000\r\n", "",
		"51372 RTP/AVP 96", "0 RTP/AVP 96",
		"a=recvonly\r\n", "a=inactive\r\n",
	).Replace(reinviteChangedOffer)
	requireUpdateBlocked(t, f.session, pionDescription(t, []byte(offer)))
	const wrongSeq = sessionRequestSequence + 1
	wrong := fmt.Sprintf("RAck: %d %d INVITE\r\n", rseq+1, sessionRequestSequence)
	f.send(t, f.request("PRACK", wrongSeq, "early-callee-wrong", "", wrong, ""))
	f.readReply(t, 481, fmt.Sprintf("%d PRACK", wrongSeq), wire)
	requireUpdateBlocked(t, f.session, pionDescription(t, []byte(offer)))

	const prackSeq = wrongSeq + 1
	right := "RAck: " + reliableRAck(rseq, f.initial) + "\r\n"
	f.send(t, f.request("PRACK", prackSeq, "early-callee-prack", "", right, ""))
	_, prackOK := f.readReply(t, 200, fmt.Sprintf("%d PRACK", prackSeq), wire)
	sessionBody(t, prackOK, "")
	f.requireEvent(t, "PRACK", sipforge.TransactionTransmit, 200, prackSeq)
	f.requireMedia(t)

	newLocal := "sip:callee-refreshed@" + f.transport.LocalAddr().String()
	request := f.sendUpdate(t, pionDescription(t, []byte(offer)), newLocal, invite.UpdateOptions{})
	requireReinviteSDP(t, request, offer)
	f.send(t, sessionResponse(request, 200, "OK", "", f.peerContact, answer))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	f.requireMedia(t)
	checkUpdateDescriptions(t, f.session, offer, answer)
	if f.session.Info().State != invite.Early {
		t.Fatalf("callee UPDATE changed early dialog state: %+v", f.session.Info())
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)

	sessionSendResponse(t, f.session, invite.Early, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
	_, final := f.readReply(t, 200, sessionHeader(f.initial, "CSeq"))
	if got := sessionHeader(final, "Contact"); got != "<"+newLocal+">" {
		t.Fatalf("INVITE final Contact = %q, want refreshed <%s>", got, newLocal)
	}
	sessionState(t, f.states, invite.Early, invite.Connecting)
	f.ackInitial(t, fullDescription)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	checkUpdateDescriptions(t, f.session, offer, answer)
	sessionNoEvent(t, f.media)
}
