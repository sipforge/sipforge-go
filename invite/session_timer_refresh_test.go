package invite_test

import (
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
)

func TestSessionTimerScheduled422LearnsOnlyTheCurrentDialogsMinimum(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 140 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionClient, "", false)
	f.confirmClient(t, timerAllowUpdate+"Session-Expires: 90;refresher=uac\r\n")
	f.clock.advanceNext(t)
	initial := f.read(t, "UPDATE")
	requireSessionTimerFields(t, initial, "90", "90", "uac")
	f.send(t, reliableResponse(initial, 422, "", "", "Min-SE: 120\r\n", ""))
	f.expectRequestEvent(t, initial, 422, sipforge.TransactionReceive)
	// No virtual clock step is needed for interval correction.
	retry := f.read(t, "UPDATE")
	requireSessionTimerFields(t, retry, "120", "120", "uac")
	if sessionHeader(retry, "Via") == sessionHeader(initial, "Via") || sessionHeader(retry, "CSeq") == sessionHeader(initial, "CSeq") {
		t.Fatal("scheduled 422 retry reused the original transaction")
	}
	for _, name := range []string{"Call-ID", "From", "To"} {
		if sessionHeader(retry, name) != sessionHeader(initial, name) {
			t.Fatalf("scheduled 422 retry changed dialog %s", name)
		}
	}
	f.send(t, reliableResponse(retry, 200, "", f.peerContact, "Session-Expires: 120;refresher=uac\r\n", ""))
	f.expectRequestEvent(t, retry, 200, sipforge.TransactionReceive)
	localDue := f.clock.next(t)

	incoming := f.request("UPDATE", 610, "session-timer-minimum-150",
		"Supported: timer\r\nMin-SE: 150\r\nSession-Expires: 150;refresher=uas\r\n")
	f.send(t, incoming)
	wire, reply := sessionUDPRead(t, f.peer)
	if reply.StatusCode() != 200 || sessionHeader(reply, "CSeq") != "610 UPDATE" {
		t.Fatalf("incoming 150-second refresh response = %q", wire)
	}
	requireSessionTimerFields(t, reply, "150", "", "uas")
	event := f.expectRequestEvent(t, parseDescriptionMessage(t, incoming), 200, sipforge.TransactionTransmit)
	next := f.clock.next(t)
	requireTimerAt(t, next, event.at.Add(75*time.Second-100*time.Millisecond), event.at.Add(75*time.Second+time.Millisecond))
	if !next.After(localDue) {
		t.Fatal("accepted peer refresh did not supersede earlier correction")
	}
	f.clock.advanceTo(t, next)
	later := f.read(t, "UPDATE")
	requireSessionTimerFields(t, later, "150", "150", "uac")
	f.send(t, reliableResponse(later, 200, "", f.peerContact, "Session-Expires: 150;refresher=uac\r\n", ""))
	f.expectRequestEvent(t, later, 200, sipforge.TransactionReceive)
	if err := f.session.StopSessionTimers(); err != nil {
		t.Fatal(err)
	}
	sessionNoEvent(t, f.states)
	sessionNoEvent(t, f.media)

	options := ninetySecondTimer(invite.SessionTimerSupported)
	options.Interval = 180 * time.Second
	sibling := openSessionTimerPeerOnService(t, f.endpoint, f.service, f.clock, options, sipforge.TransactionClient, "", false)
	requireSessionTimerFields(t, sibling.initial, "180", "90", "")
	sibling.confirmClient(t, timerAllowUpdate+"Session-Expires: 180;refresher=uac\r\n")
	sibling.clock.advanceNext(t)
	refresh := sibling.read(t, "UPDATE")
	requireSessionTimerFields(t, refresh, "180", "90", "uac")
}

func TestSessionTimerRefresherRoleIsRelativeToEachExchange(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 135 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionServer,
		timerAllowUpdate+"Supported: timer\r\nSession-Expires: 90;refresher=uas\r\n", false)
	success := f.sendServerSuccess(t, f.prepareServerSuccess(t))
	requireSessionTimerFields(t, success, "90", "", "uas")
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.ackServer(t)

	f.clock.advanceNext(t)
	refresh := f.read(t, "UPDATE")
	requireSessionTimerFields(t, refresh, "90", "90", "uac")
	f.send(t, reliableResponse(refresh, 200, "", f.peerContact, "Session-Expires: 90;refresher=uac\r\n", ""))
	received := f.expectRequestEvent(t, refresh, 200, sipforge.TransactionReceive)
	next := f.clock.next(t)
	requireTimerAt(t, next, received.at.Add(45*time.Second-time.Millisecond), received.at.Add(45*time.Second+time.Millisecond))

	incoming := f.request("UPDATE", sessionRequestSequence+1, "session-timer-new-requester",
		"Supported: timer\r\nSession-Expires: 90;refresher=uac\r\n")
	f.send(t, incoming)
	wire, reply := sessionUDPRead(t, f.peer)
	if reply.StatusCode() != 200 || sessionHeader(reply, "CSeq") != "315 UPDATE" {
		t.Fatalf("other requester's refresh = %q", wire)
	}
	requireSessionTimerFields(t, reply, "90", "", "uac")
	sent := f.expectRequestEvent(t, parseDescriptionMessage(t, incoming), 200, sipforge.TransactionTransmit)
	requireTimerAt(t, f.clock.next(t), sent.at.Add(60*time.Second-100*time.Millisecond), sent.at.Add(60*time.Second+time.Millisecond))
	f.clock.advanceTo(t, next)
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	sessionNoEvent(t, f.states)
	sessionNoEvent(t, f.media)
}

func TestSessionTimerLearnedMinimumSurvivesOptionalDeactivationAndGlare(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionClient, "", false)
	f.confirmClient(t, timerAllowUpdate+"Session-Expires: 90;refresher=uac\r\n")
	f.clock.advanceNext(t)
	initial := f.read(t, "UPDATE")
	f.send(t, reliableResponse(initial, 422, "", "", "Min-SE: 120\r\n", ""))
	f.expectRequestEvent(t, initial, 422, sipforge.TransactionReceive)
	corrected := f.read(t, "UPDATE")
	requireSessionTimerFields(t, corrected, "120", "120", "uac")
	f.send(t, sessionResponse(corrected, 200, "OK", "", f.peerContact, ""))
	f.expectRequestEvent(t, corrected, 200, sipforge.TransactionReceive)
	f.clock.assertIdle(t)

	draft, err := f.session.PrepareUpdate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendUpdate(t.Context(), draft, invite.UpdateOptions{}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	manual := f.read(t, "UPDATE")
	requireSessionTimerFields(t, manual, "", "120", "")
	if !reliableContains(manual, "Supported", "timer") {
		t.Fatal("inactive optional profile stopped advertising timer support")
	}
	f.send(t, reliableResponse(manual, 491, "", "", "Min-SE: 150\r\n", ""))
	f.expectRequestEvent(t, manual, 491, sipforge.TransactionReceive)
	next, err := f.session.PrepareUpdate(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Release()
	requireSessionTimerFields(t, next.Message(), "", "120", "")
	f.clock.advanceTo(t, f.clock.getNow().Add(4*time.Minute))
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	f.clock.assertIdle(t)
	sessionNoEvent(t, f.states)
}
