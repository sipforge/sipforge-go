package invite_test

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReinviteEndingBoundsProceedingAndPreservesLateACK(t *testing.T) {
	for _, tc := range []struct {
		name       string
		byPeer     bool
		early      bool
		lateAnswer bool
	}{
		{name: "local BYE after provisional", early: true},
		{name: "local BYE before provisional"},
		{name: "peer BYE after provisional", byPeer: true, early: true},
		{name: "peer BYE before provisional", byPeer: true},
		{name: "late success after local BYE and provisional", lateAnswer: true},
		{name: "late success after provisional and peer BYE", byPeer: true, early: true, lateAnswer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const wait = 400 * time.Millisecond
			provisional, destroyed := make(chan sipforge.TransactionInfo, 4), make(chan sipforge.TransactionInfo, 4)
			f := establishReinvite(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond, T2: 160 * time.Millisecond, TD: wait}, sipforge.TransactionClient, invite.SessionOptions{
				OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
					info := tx.Info()
					if info.Method.Kind() != sip.MethodInvite {
						return
					}
					if event.Kind == sipforge.TransactionReceive && event.State == sipforge.TransactionProceeding && event.StatusCode == 180 {
						provisional <- info
					}
					if event.State == sipforge.TransactionDestroyed {
						destroyed <- info
					}
				},
			})
			request := f.outgoing(t, pionDescription(t, []byte(reinviteChangedOffer)), invite.ReinviteOptions{})
			sequence, _, _ := strings.Cut(sessionHeader(request, "CSeq"), " ")
			seq, err := strconv.ParseUint(sequence, 10, 32)
			if err != nil {
				t.Fatal(err)
			}
			progress := func() sipforge.TransactionInfo {
				t.Helper()
				f.send(t, sessionResponse(request, 180, "Ringing", "", "", ""))
				info := sessionEvent(t, provisional)
				if info.CSeq != uint32(seq) {
					t.Fatalf("provisional CSeq = %d, want %d", info.CSeq, seq)
				}
				return info
			}
			var received sipforge.TransactionInfo
			if tc.early {
				received = progress()
			}
			beforeEnd := time.Now()
			if tc.byPeer {
				f.send(t, f.request("BYE", "bounds-client-proceeding", 5, "", nil))
				deadline := beforeEnd.Add(sessionTestWait)
				for {
					wire, reply := sessionUDPReadUntil(t, f.peer, deadline)
					if reply.StatusCode() == 200 && sessionHeader(reply, "CSeq") == "5 BYE" {
						break
					}
					if reply.Method().Kind() != sip.MethodInvite || sessionHeader(reply, "CSeq") != sessionHeader(request, "CSeq") {
						t.Fatalf("unexpected datagram before BYE response: %q", wire)
					}
				}
			} else {
				end := sessionPrepareEnd(t, f.session, sip.MethodBye, sessionLocalEnd)
				sessionSendEnd(t, end)
				_, bye := sessionUDPRequest(t, f.peer, sip.MethodBye)
				f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
			}
			sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
			if !tc.early {
				received = progress()
			}

			if tc.lateAnswer {
				success := sessionResponse(request, 200, "OK", "", "sip:callee@"+sessionPeerAddress(f.peer).String(), reinviteChangedAnswer)
				f.send(t, success)
				first, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
				sessionACKIdentity(t, ack, request, "reinvite-peer")
				sessionBody(t, ack, "")
				f.checkMedia(t, fullDescription, sessionAnswer)
				// The accepted response supersedes the Proceeding deadline
				// with its own replay lifetime.
				sessionUDPQuiet(t, f.peer, wait+30*time.Millisecond)
				f.send(t, success)
				replay, _ := sessionUDPRequest(t, f.peer, sip.MethodAck)
				if !bytes.Equal(first, replay) {
					t.Fatal("late success replay after the end deadline changed ACK")
				}
				sessionNoEvent(t, destroyed)
				sessionNoEvent(t, f.media)
				sessionNoEvent(t, f.states)
				return
			}

			timer := time.NewTimer(time.Until(beforeEnd.Add(wait + 800*time.Millisecond)))
			defer timer.Stop()
			select {
			case info := <-destroyed:
				if info.CSeq != uint32(seq) || info.Key != received.Key {
					t.Fatalf("retired transaction = %+v, want the ended re-INVITE %+v", info, received)
				}
			case <-timer.C:
				t.Fatalf("ended re-INVITE %d stayed in Proceeding beyond the bounded window", seq)
			}
			if retained := f.endpoint.FindTransaction(received.Key); retained != nil {
				retained.Release()
				t.Fatal("ended re-INVITE retained its transaction slot")
			}
			sessionNoEvent(t, f.states)
		})
	}
}
