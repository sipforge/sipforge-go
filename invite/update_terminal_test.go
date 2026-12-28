package invite_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestUpdateTerminalFailureEndsEstablishedDialogWithoutACK(t *testing.T) {
	for _, status := range []int{481, 408, 0} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 40 * time.Millisecond, T2: 90 * time.Millisecond, TD: 300 * time.Millisecond},
				sipforge.TransactionClient, fullDescription, "")
			f.confirm(t, updateAllow)
			request := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
			if status != 0 {
				f.send(t, sessionResponse(request, status, sip.DefaultReasonPhrase(status), "", "", ""))
			}
			deadline := time.Now().Add(sessionTestWait)
			var bye *sip.Message
			for bye == nil {
				wire, result := sessionUDPReadUntil(t, f.peer, deadline)
				if result.Method().Kind() == sip.MethodBye {
					bye = result
					break
				}
				if string(result.Method().Token()) != updateMethod || sessionHeader(request, "Via") != sessionHeader(result, "Via") ||
					sessionHeader(request, "CSeq") != sessionHeader(result, "CSeq") {
					t.Fatalf("unexpected wire traffic after UPDATE loss: %q", wire)
				}
			}
			if sessionHeader(bye, "Call-ID") != sessionHeader(request, "Call-ID") || sessionHeader(bye, "From") != f.local ||
				sessionHeader(bye, "To") != f.remote {
				t.Fatal("dialog-loss BYE did not address the UPDATE dialog")
			}
			f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
			event := sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
			wanted := status
			if status == 0 {
				wanted = 408
			}
			if event.Cause.Code != wanted || event.Cause.Received != (status != 0) {
				t.Fatalf("terminated UPDATE cause = %+v, want %d received=%t", event.Cause, wanted, status != 0)
			}
			if status == 0 && !errors.Is(event.Cause.Err, sipforge.ErrTransactionTimeout) {
				t.Fatalf("local UPDATE timeout cause = %+v", event.Cause)
			}
			sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
		})
	}
}

func TestUpdateEarlyCalleeLossSendsUnsuccessfulInviteFinal(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 130 * time.Millisecond}, sipforge.TransactionServer, fullDescription, updateAllow)
	sessionSendResponse(t, f.session, invite.Null, 180, "Ringing", nil)
	_, progress := f.readReply(t, 180, sessionHeader(f.initial, "CSeq"))
	f.local = sessionHeader(progress, "To")
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	request := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
	f.send(t, sessionResponse(request, 481, sip.DefaultReasonPhrase(481), "", "", ""))
	_, final := f.readReply(t, 480, sessionHeader(f.initial, "CSeq"))
	f.send(t, sessionWireDialogRequest(f.initial, f.localContact, "ACK", sessionHeader(f.initial, "Via"),
		sessionHeader(final, "To"), sessionRequestSequence))
	event := sessionState(t, f.states, invite.Early, invite.Disconnected)
	if event.Cause.Code != 481 || !event.Cause.Received {
		t.Fatalf("early callee did not preserve original UPDATE cause: %+v", event.Cause)
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
}

func TestUpdateOptionalRetryIsANewTransactionWithFiniteBudget(t *testing.T) {
	for _, tc := range []struct {
		name      string
		role      sipforge.TransactionRole
		minimum   time.Duration
		maximum   time.Duration
		finalCode int
	}{
		{name: "call-ID creator", role: sipforge.TransactionClient, minimum: 2100 * time.Millisecond, maximum: 4 * time.Second, finalCode: 491},
		{name: "other endpoint", role: sipforge.TransactionServer, maximum: 2 * time.Second, finalCode: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, tc.role, fullDescription, updateAllow)
			f.confirm(t, updateAllow)
			before := f.sendUpdate(t, nil, "", invite.UpdateOptions{RetryOn491: true})
			start := time.Now()
			f.send(t, sessionResponse(before, 491, "Request Pending", "", "", ""))
			f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 491, 0)

			_, retry := sessionUDPReadUntil(t, f.peer, start.Add(tc.maximum+450*time.Millisecond))
			if elapsed := time.Since(start); elapsed < tc.minimum || string(retry.Method().Token()) != updateMethod {
				t.Fatalf("unexpected retry method %q after %v, want UPDATE at or after %v", retry.Method().Token(), elapsed, tc.minimum)
			}
			if sessionHeader(retry, "Via") == sessionHeader(before, "Via") || sessionHeader(retry, "CSeq") == sessionHeader(before, "CSeq") {
				t.Fatal("UPDATE retry reused an old transaction")
			}
			for _, name := range []string{"Call-ID", "From", "To", "Contact"} {
				if sessionHeader(before, name) != sessionHeader(retry, name) {
					t.Fatalf("retry changed logical UPDATE %s", name)
				}
			}
			sessionBody(t, retry, "")
			f.send(t, sessionResponse(retry, tc.finalCode, sip.DefaultReasonPhrase(tc.finalCode), "", f.peerContact, ""))
			f.requireEvent(t, updateMethod, sipforge.TransactionReceive, tc.finalCode, 0)
			if tc.finalCode == 491 {
				sessionUDPQuiet(t, f.peer, 4100*time.Millisecond)
			} else {
				sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
			}
			sessionNoEvent(t, f.states)
			if f.session.Info().State != invite.Confirmed {
				t.Fatalf("491 retry changed dialog state: %+v", f.session.Info())
			}
		})
	}
}

func TestUpdatePendingApplicationDecisionIsBounded(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 80 * time.Millisecond, T2: 130 * time.Millisecond, TD: 260 * time.Millisecond},
		sipforge.TransactionClient, fullDescription, "")
	f.confirm(t, updateAllow)
	const sequence = 605
	f.send(t, f.request(updateMethod, sequence, "update-waits-for-app", f.peerContact, "", reinviteChangedAnswer))
	f.requireOffer(t, reinviteChangedAnswer)
	f.requireControl(t, sequence, reinviteChangedAnswer)
	_, timeout := f.readReply(t, 504, "605 UPDATE")
	sessionBody(t, timeout, "")
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 504, sequence)
	checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)
	const successor = sequence + 1
	f.send(t, f.request(updateMethod, successor, "update-after-app-timeout", f.peerContact, "", ""))
	f.requireControl(t, successor, "")
	f.answerUpdate(t, 200, nil)
	_, ok := f.readReply(t, 200, "606 UPDATE")
	sessionBody(t, ok, "")
	sessionNoEvent(t, f.states)
}

func TestUpdateEarlyCallerLossRemainsBoundToItsFork(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, fullDescription, "")
	f.send(t, reliableResponse(f.initial, 183, "update-peer", f.peerContact, updateAllow, sessionAnswer))
	sessionState(t, f.states, invite.Calling, invite.Early)
	if preview := sessionEvent(t, f.media); !preview.Preview || preview.Err != nil {
		t.Fatalf("early branch preview = %+v", preview)
	}
	request := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
	f.send(t, sessionResponse(request, 481, sip.DefaultReasonPhrase(481), "", "", ""))
	_, bye := sessionUDPRequest(t, f.peer, sip.MethodBye)
	if got := sessionHeader(bye, "To"); got != f.remote {
		t.Fatalf("UPDATE loss BYE To = %q, want exact early dialog %q", got, f.remote)
	}
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))

	// A success that crosses the early BYE still owns its INVITE ACK.
	f.send(t, reliableResponse(f.initial, 200, "update-peer", f.peerContact, updateAllow, sessionAnswer))
	_, oldACK := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, oldACK, f.initial, "update-peer")
	_, lateEnd := sessionUDPRequest(t, f.peer, sip.MethodBye)
	if got := sessionHeader(lateEnd, "To"); got != f.remote {
		t.Fatalf("late BYE To = %q, want failed branch %q", got, f.remote)
	}
	f.send(t, sessionResponse(lateEnd, 200, "OK", "", "", ""))

	otherTarget := "sip:surviving-fork@" + sessionPeerAddress(f.peer).String()
	f.send(t, reliableResponse(f.initial, 200, "update-survives", otherTarget, updateAllow, reinviteChangedAnswer))
	sessionState(t, f.states, invite.Early, invite.Connecting)
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, f.initial, "update-survives")
	requireUpdateTarget(t, ack, otherTarget, "")
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	f.requireMedia(t)
	checkUpdateDescriptions(t, f.session, fullDescription, reinviteChangedAnswer)
	sessionNoEvent(t, f.states)
}
