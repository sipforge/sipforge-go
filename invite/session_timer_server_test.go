package invite_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSessionTimerServerStopCompletesPreparedResponse(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		invite.SessionTimerOptions{Policy: invite.SessionTimerRequired, Minimum: 120 * time.Second, Interval: 180 * time.Second},
		sipforge.TransactionServer, "Supported: timer\r\nSession-Expires: 120;refresher=uac\r\n", false)
	success := f.prepareServerSuccess(t)
	requireSessionTimerFields(t, success.Message(), "120", "", "uac")
	if err := f.session.StopSessionTimers(); err != nil {
		success.Release()
		t.Fatal(err)
	}
	sent := f.sendServerSuccess(t, success)
	requireSessionTimerFields(t, sent, "120", "", "uac")
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.ackServer(t)
	f.clock.assertIdle(t)
}

func TestSessionTimerServerRejectsInvalidRefreshWithoutRearming(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		invite.SessionTimerOptions{Policy: invite.SessionTimerRequired, Minimum: 120 * time.Second, Interval: 180 * time.Second},
		sipforge.TransactionServer, timerAllowUpdate+"Supported: timer\r\nSession-Expires: 120;refresher=uac\r\n", false)
	f.sendServerSuccess(t, f.prepareServerSuccess(t))
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.ackServer(t)
	due := f.clock.next(t)

	readFinal := func(method string, sequence, code int) *sip.Message {
		t.Helper()
		wanted := fmt.Sprintf("%d %s", sequence, method)
		for {
			wire, out := sessionUDPRead(t, f.peer)
			if sessionHeader(out, "CSeq") == wanted {
				if out.StatusCode() == code {
					return out
				}
				if out.StatusCode() == 100 {
					continue
				}
			}
			t.Fatalf("refresh final = %q, want %d %s", wire, code, wanted)
		}
	}
	for i, method := range []string{"UPDATE", "INVITE"} {
		sequence := sessionRequestSequence + i + 1
		branch := "too-short-timer-" + method
		f.send(t, f.request(method, sequence, branch, "Supported: timer\r\nx: 90;refresher=uac\r\nMin-SE: 90\r\n"))
		rejected := readFinal(method, sequence, 422)
		requireSessionTimerFields(t, rejected, "", "120", "")
		f.expectEvent(t, method, 422, sipforge.TransactionTransmit)
		if method == "INVITE" {
			f.send(t, f.request("ACK", sequence, branch, ""))
		}
		if next := f.clock.next(t); !next.Equal(due) {
			t.Fatalf("422 for %s rearmed expiration from %s to %s", method, due, next)
		}
	}
	if err := f.session.StopSessionTimers(); err != nil {
		t.Fatal(err)
	}
	const afterStop = sessionRequestSequence + 3
	f.send(t, f.request("UPDATE", afterStop, "requires-stopped-timer", "Supported: timer\r\nRequire: timer\r\nSession-Expires: 180\r\n"))
	rejected := readFinal("UPDATE", afterStop, 420)
	if !reliableContains(rejected, "Unsupported", "timer") {
		t.Fatalf("stopped timer refusal omitted Unsupported: timer: %q", sessionHeader(rejected, "Unsupported"))
	}
	f.expectEvent(t, "UPDATE", 420, sipforge.TransactionTransmit)
	f.clock.assertIdle(t)
	sessionNoEvent(t, f.states)
}
