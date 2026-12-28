package invite_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSessionTimerScheduledTerminalUpdateEndsOnce(t *testing.T) {
	for _, status := range []int{481, 408, 0} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 40 * time.Millisecond, T2: 90 * time.Millisecond, TD: 300 * time.Millisecond},
				ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionClient, "", false)
			f.confirmClient(t, timerAllowUpdate+"Session-Expires: 90;refresher=uac\r\n")
			f.clock.advanceNext(t)
			refresh := f.read(t, "UPDATE")
			if status != 0 {
				f.send(t, sessionResponse(refresh, status, sip.DefaultReasonPhrase(status), "", "", ""))
			}
			code := status
			if code == 0 {
				code = 408
			}
			deadline := time.Now().Add(sessionTestWait)
			for {
				wire, result := sessionUDPReadUntil(t, f.peer, deadline)
				if result.Method().Kind() == sip.MethodBye {
					requireTimerBYECause(t, result, code)
					if sessionHeader(result, "From") != f.local || sessionHeader(result, "To") != f.remote ||
						sessionHeader(result, "Call-ID") != sessionHeader(refresh, "Call-ID") {
						t.Fatalf("terminal timer BYE changed the dialog: %q", wire)
					}
					f.send(t, sessionResponse(result, 200, "OK", "", "", ""))
					break
				}
				if string(result.Method().Token()) != "UPDATE" || sessionHeader(result, "CSeq") != sessionHeader(refresh, "CSeq") ||
					sessionHeader(result, "Via") != sessionHeader(refresh, "Via") {
					t.Fatalf("unexpected SIP after scheduled UPDATE failure: %q", wire)
				}
			}
			event := sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
			if event.Cause.Code != code || event.Cause.Received != (status != 0) {
				t.Fatalf("timer terminal cause = %+v, want %d received=%t", event.Cause, code, status != 0)
			}
			if status == 0 && !errors.Is(event.Cause.Err, sipforge.ErrTransactionTimeout) {
				t.Fatalf("scheduled transaction timeout cause = %+v", event.Cause)
			}
			f.clock.advanceTo(t, f.clock.getNow().Add(4*time.Minute))
			sessionUDPQuiet(t, f.peer, 30*time.Millisecond)
			f.clock.assertIdle(t)
			sessionNoEvent(t, f.states)
		})
	}
}

func TestSessionTimerMalformedSuccessPreservesDeadline(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionClient, "", false)
	f.confirmClient(t, timerAllowUpdate+"Session-Expires: 90;refresher=uac\r\n")
	f.clock.advanceNext(t)
	refresh := f.read(t, "UPDATE")
	expiry := f.clock.next(t)
	f.send(t, reliableResponse(refresh, 200, "", f.peerContact, "Session-Expires: 90;refresher=unknown\r\n", ""))
	rejected := f.expectRequestEvent(t, refresh, 200, sipforge.TransactionReceive)
	if rejected.err == nil || !strings.Contains(strings.ToLower(rejected.err.Error()), "timer") {
		t.Fatalf("malformed successful response was not reported: %+v", rejected)
	}
	if due := f.clock.next(t); !due.Equal(expiry) {
		t.Fatalf("malformed timer result moved deadline from %v to %v", expiry, due)
	}
	f.clock.advanceTo(t, expiry)
	bye := f.read(t, "BYE")
	requireTimerBYECause(t, bye, 408)
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
	event := sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
	if event.Cause.Code != 408 {
		t.Fatalf("hard expiry after malformed 200 = %+v", event.Cause)
	}
}

func TestSessionTimerHardExpiryWhileUpdateIsUnansweredSuppressesLateRearm(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 160 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionClient, "", false)
	f.confirmClient(t, timerAllowUpdate+"Session-Expires: 90;refresher=uac\r\n")
	initial := f.expectRequestEvent(t, f.initial, 200, sipforge.TransactionReceive)
	f.clock.advanceNext(t)
	refresh := f.read(t, "UPDATE")
	hard := f.clock.next(t)
	requireTimerAt(t, hard, initial.at.Add(90*time.Second-time.Millisecond), initial.at.Add(90*time.Second+time.Millisecond))
	f.clock.advanceTo(t, hard.Add(-time.Millisecond))
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	f.clock.advanceTo(t, hard)
	bye := f.read(t, "BYE")
	requireTimerBYECause(t, bye, 408)

	// The outstanding UPDATE can still report a wire result, but cannot
	// restore an epoch after hard expiry has sent the termination request.
	f.send(t, reliableResponse(refresh, 200, "", f.peerContact, "Session-Expires: 90;refresher=uac\r\n", ""))
	f.expectRequestEvent(t, refresh, 200, sipforge.TransactionReceive)
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
	ended := sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
	if ended.Cause.Code != 408 || ended.Cause.Received {
		t.Fatalf("hard session expiry yielded cause %+v, want local 408", ended.Cause)
	}
	f.clock.advanceTo(t, hard.Add(10*time.Minute))
	sessionUDPQuiet(t, f.peer, 30*time.Millisecond)
	f.clock.assertIdle(t)
	sessionNoEvent(t, f.states)
}

func TestSessionTimerRemoteExpiryWaitsForInitialServerACK(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionServer,
		timerAllowUpdate+"Supported: timer\r\nSession-Expires: 90;refresher=uac\r\n", false)
	success := f.sendServerSuccess(t, f.prepareServerSuccess(t))
	requireSessionTimerFields(t, success, "90", "", "uac")
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.clock.advanceNext(t)
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	if state := f.session.Info().State; state != invite.Connecting {
		t.Fatalf("missing refresh bypassed initial successful INVITE ACK: %v", state)
	}
	f.ackServer(t)
	bye := f.read(t, "BYE")
	requireTimerBYECause(t, bye, 408)
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
	if event := sessionState(t, f.states, invite.Confirmed, invite.Disconnected); event.Cause.Code != 408 {
		t.Fatalf("delayed timeout BYE yielded cause %+v", event.Cause)
	}
	f.clock.assertIdle(t)
}
