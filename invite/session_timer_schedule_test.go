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

func TestSessionTimerScheduledMethodUsesReceiptTimeAndOrdinaryACK(t *testing.T) {
	for _, useUpdate := range []bool{false, true} {
		t.Run(fmt.Sprintf("update=%t", useUpdate), func(t *testing.T) {
			f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 160 * time.Millisecond},
				ninetySecondTimer(invite.SessionTimerRequired), sipforge.TransactionClient, "", true)
			fields := "Supported: timer\r\nx: 90\r\n"
			if useUpdate {
				fields += timerAllowUpdate
			}
			f.clientFinal(t, f.initial, fields)
			event := f.expectEvent(t, "INVITE", 200, sipforge.TransactionReceive)
			sessionState(t, f.states, invite.Calling, invite.Connecting)
			// The receipt establishes the timer before an application ACK.
			beforeACK := f.clock.next(t)
			f.clock.advanceTo(t, f.clock.getNow().Add(20*time.Second))
			f.acknowledgeClient(t, f.initial, true)
			sessionState(t, f.states, invite.Connecting, invite.Confirmed)
			requireReinviteSuccessfulMedia(t, f.media)
			due := f.clock.next(t)
			if !due.Equal(beforeACK) {
				t.Fatalf("delayed ACK moved the timer from %v to %v", beforeACK, due)
			}
			requireTimerAt(t, due, event.at.Add(45*time.Second-time.Millisecond), event.at.Add(45*time.Second+time.Millisecond))

			f.clientFinal(t, f.initial, strings.Replace(fields, "x: 90", "x: 120;refresher=uas", 1))
			f.acknowledgeClient(t, f.initial, false)
			if repeated := f.clock.next(t); !repeated.Equal(due) {
				t.Fatalf("duplicate INVITE 2xx changed timer deadline from %v to %v", due, repeated)
			}
			f.clock.advanceTo(t, due.Add(-time.Second))
			sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
			f.clock.advanceTo(t, due)

			method, body := "INVITE", sessionAnswer
			if useUpdate {
				method, body = "UPDATE", ""
			}
			request := f.read(t, method)
			if useUpdate {
				sessionBody(t, request, "")
			} else {
				requireReinviteSDP(t, request, fullDescription)
			}
			if !reliableContains(request, "Supported", "timer") || !reliableContains(request, "Require", "timer") {
				t.Fatal("scheduled refresh lost its timer policy")
			}
			requireSessionTimerFields(t, request, "90", "90", "uac")
			f.send(t, reliableResponse(request, 200, "", f.peerContact, "Session-Expires: 90;refresher=uac\r\n", body))
			committed := f.expectRequestEvent(t, request, 200, sipforge.TransactionReceive)
			if useUpdate {
				sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
				sessionNoEvent(t, f.media)
			} else {
				f.acknowledgeClient(t, request, false)
				requireReinviteSuccessfulMedia(t, f.media)
			}
			checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)
			requireTimerAt(t, f.clock.next(t), committed.at.Add(45*time.Second-time.Millisecond), committed.at.Add(45*time.Second+time.Millisecond))
			sessionNoEvent(t, f.states)
		})
	}
}

func TestSessionTimerOptionalAndFallbackDeactivateWithoutNegotiatedInterval(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprintf("fallback=%t", fallback), func(t *testing.T) {
			policy := invite.SessionTimerSupported
			if fallback {
				policy = invite.SessionTimerFallback
			}
			f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
				ninetySecondTimer(policy), sipforge.TransactionClient, "", false)
			f.confirmClient(t, timerAllowUpdate)
			if fallback {
				event := f.expectEvent(t, "INVITE", 200, sipforge.TransactionReceive)
				requireTimerAt(t, f.clock.next(t), event.at.Add(45*time.Second-time.Millisecond), event.at.Add(45*time.Second+time.Millisecond))
				f.clock.advanceNext(t)
				refresh := f.read(t, "UPDATE")
				requireSessionTimerFields(t, refresh, "90", "90", "uac")
				f.send(t, sessionResponse(refresh, 200, "OK", "", f.peerContact, ""))
				f.expectEvent(t, "UPDATE", 200, sipforge.TransactionReceive)
			}
			f.clock.advanceTo(t, f.clock.getNow().Add(10*time.Minute))
			sessionUDPQuiet(t, f.peer, 35*time.Millisecond)
			f.clock.assertIdle(t)
			if f.session.Info().State != invite.Confirmed {
				t.Fatal("optional timer deactivation ended the dialog")
			}
			sessionNoEvent(t, f.states)
			sessionNoEvent(t, f.media)
		})
	}
}

func TestSessionTimerStopLetsAdmittedRefreshSettleWithoutRearming(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionClient, "", false)
	f.confirmClient(t, timerAllowUpdate+"Session-Expires: 90;refresher=uac\r\n")
	f.clock.advanceNext(t)
	request := f.read(t, "UPDATE")
	for range 2 {
		if err := f.session.StopSessionTimers(); err != nil {
			t.Fatal(err)
		}
	}
	f.send(t, reliableResponse(request, 200, "", f.peerContact, "Session-Expires: 90;refresher=uac\r\n", ""))
	f.expectEvent(t, "UPDATE", 200, sipforge.TransactionReceive)
	f.clock.advanceTo(t, f.clock.getNow().Add(10*time.Minute))
	sessionUDPQuiet(t, f.peer, 40*time.Millisecond)
	f.clock.assertIdle(t)
	if f.session.Info().State != invite.Confirmed {
		t.Fatal("stopping maintenance ended the session")
	}
	sessionNoEvent(t, f.states)

	f.send(t, f.request("BYE", 610, "session-timer-stopped-peer-bye", ""))
	wire, response := sessionUDPRead(t, f.peer)
	if response.StatusCode() != 200 || sessionHeader(response, "CSeq") != "610 BYE" {
		t.Fatalf("later ordinary BYE response = %q", wire)
	}
	sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
}

func TestSessionTimerRemoteRefreshRearmsAtResponseTransmission(t *testing.T) {
	controls := make(chan invite.UpdateEvent, 1)
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionServer,
		timerAllowUpdate+"Supported: timer\r\nSession-Expires: 90;refresher=uac\r\n", false, func(options *invite.SessionOptions) {
			options.OnUpdate = func(_ *invite.Session, event invite.UpdateEvent) invite.UpdateMode {
				controls <- event
				return invite.UpdateManual
			}
		})
	firstDraft := f.prepareServerSuccess(t)
	before := time.Now()
	response := f.sendServerSuccess(t, firstDraft)
	requireSessionTimerFields(t, response, "90", "", "uac")
	initialTx := f.expectEvent(t, "INVITE", 200, sipforge.TransactionTransmit)
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.ackServer(t)
	old := f.clock.next(t)
	requireTimerAt(t, old, before.Add(60*time.Second), initialTx.at.Add(60*time.Second+time.Millisecond))

	peerUpdate := f.request("UPDATE", sessionRequestSequence+1, "remote-session-timer-refresh",
		"Supported: timer\r\nSession-Expires: 120;refresher=uac\r\n")
	f.send(t, peerUpdate)
	if control := sessionEvent(t, controls); control.CSeq != sessionRequestSequence+1 || control.Offer != nil {
		t.Fatalf("peer timer UPDATE control = %+v", control)
	}
	draft, err := f.session.PrepareUpdateResponse(200, "OK", nil)
	if err != nil {
		t.Fatal(err)
	}
	before = time.Now()
	if err := f.session.SendUpdateResponse(t.Context(), draft); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	first, refreshed := sessionUDPRead(t, f.peer)
	if refreshed.StatusCode() != 200 || sessionHeader(refreshed, "CSeq") != "315 UPDATE" {
		t.Fatalf("remote refresh success = %q", first)
	}
	requireSessionTimerFields(t, refreshed, "120", "", "uac")
	transmitted := f.expectEvent(t, "UPDATE", 200, sipforge.TransactionTransmit)
	due := f.clock.next(t)
	requireTimerAt(t, due, before.Add(88*time.Second), transmitted.at.Add(88*time.Second+time.Millisecond))
	f.send(t, peerUpdate)
	replay, _ := sessionUDPRead(t, f.peer)
	if string(replay) != string(first) || !f.clock.next(t).Equal(due) {
		t.Fatal("duplicate peer UPDATE changed response or timer epoch")
	}
	f.clock.advanceTo(t, old)
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	f.clock.advanceTo(t, due)
	bye := f.read(t, "BYE")
	requireTimerBYECause(t, bye, 408)
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
	ended := sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
	if ended.Cause.Code != 408 || ended.Cause.Received {
		t.Fatalf("missing remote refresh cause = %+v", ended.Cause)
	}
	f.clock.advanceTo(t, f.clock.getNow().Add(3*time.Minute))
	sessionUDPQuiet(t, f.peer, 30*time.Millisecond)
	sessionNoEvent(t, f.states)
	f.clock.assertIdle(t)
}

func requireTimerBYECause(t *testing.T, bye *sip.Message, code int) {
	t.Helper()
	reason := sessionHeader(bye, "Reason")
	if !strings.HasPrefix(reason, "SIP;") || !strings.Contains(reason, fmt.Sprintf("cause=%d", code)) {
		t.Fatalf("timer BYE Reason = %q, want SIP cause %d", reason, code)
	}
	if !reliableContains(bye, "Supported", "timer") {
		t.Fatal("timer BYE omitted Supported: timer")
	}
	requireSessionTimerFields(t, bye, "", "", "")
}
