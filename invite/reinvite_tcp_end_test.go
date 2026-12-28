package invite_test

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReinviteUASTCPTerminalResponseAfterPeerBYE(t *testing.T) {
	for _, tc := range []struct {
		name      string
		executed  bool
		wantFinal int
		wantACK   sipforge.TransactionState
	}{
		{name: "before execution", wantFinal: 487, wantACK: sipforge.TransactionConfirmed},
		{name: "after execution", executed: true, wantFinal: 200, wantACK: sipforge.TransactionAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const t1 = 150 * time.Millisecond
			const sequence = sessionRequestSequence + 1
			const byeSequence = sequence + 1
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: t1, T2: 2 * t1})
			states := make(chan invite.StateEvent, 8)
			exchanges := make(chan invite.ExchangeResult, 4)
			controls := make(chan invite.ReinviteEvent, 4)
			acked := make(chan sipforge.TransactionState, 4)
			peer, address, target, results := sessionTCPServer(t, endpoint, service, invite.SessionOptions{
				OnState:    func(_ *invite.Session, event invite.StateEvent) { states <- event },
				OnExchange: func(_ *invite.Session, result invite.ExchangeResult) { exchanges <- result },
				OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
					controls <- event
					return invite.ReinviteManual
				},
				OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
					info := tx.Info()
					if info.Role == sipforge.TransactionServer && info.Method.Kind() == sip.MethodInvite && info.CSeq == sequence &&
						event.Kind == sipforge.TransactionReceive && event.Receive != nil && event.Receive.Message().Method().Kind() == sip.MethodAck {
						acked <- event.State
					}
				},
			})

			contact := "sip:caller@" + address + ";transport=tcp"
			wire := sessionWireInvite(target, contact, address, "TCP", sdpField, []byte(fullDescription))
			initial := parseDescriptionMessage(t, wire)
			peer.write(t, wire)
			session := sessionServer(t, results)
			sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
			_, success := peer.read(t, time.Now().Add(sessionTestWait))
			if success.StatusCode() != 200 {
				t.Fatalf("initial response = %d, want 200", success.StatusCode())
			}
			sessionState(t, states, invite.Null, invite.Connecting)
			to := sessionHeader(success, "To")
			peer.write(t, sessionWireACK(target, address, "TCP", to, sessionRequestSequence, ""))
			sessionState(t, states, invite.Connecting, invite.Confirmed)
			requireReinviteSuccessfulMedia(t, exchanges)

			via := "SIP/2.0/TCP " + address + ";branch=z9hG4bK-tcp-pending-modification;rport"
			inviteCSeq := fmt.Sprintf("%d INVITE", sequence)
			offer := fmt.Appendf(nil, "INVITE %s SIP/2.0\r\nVia: %s\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\nContact: <%s>\r\n%sContent-Length: %d\r\n\r\n%s",
				target, via, sessionHeader(initial, "From"), to, sessionHeader(initial, "Call-ID"), inviteCSeq,
				contact, sdpField, len(reinviteChangedOffer), reinviteChangedOffer)
			peer.write(t, offer)
			if event := sessionEvent(t, controls); event.CSeq != sequence || event.Offer == nil {
				t.Fatalf("incoming modification response control = %+v", event)
			}
			if tc.executed {
				if err := session.SetAnswer(pionDescription(t, []byte(reinviteChangedAnswer))); err != nil {
					t.Fatal(err)
				}
				if err := session.MarkReinviteExecuted(); err != nil {
					t.Fatal(err)
				}
			}

			byeVia := "SIP/2.0/TCP " + address + ";branch=z9hG4bK-tcp-ending-bye;rport"
			peer.write(t, sessionWireDialogRequest(initial, target, "BYE", byeVia, to, byeSequence))
			deadline := time.Now().Add(sessionTestWait)
			byeCSeq := fmt.Sprintf("%d BYE", byeSequence)
			var receivedBYE bool
			var inviteFinal []byte
			for !receivedBYE || len(inviteFinal) == 0 {
				wire, reply := peer.read(t, deadline)
				cseq := sessionHeader(reply, "CSeq")
				switch {
				case cseq == byeCSeq && reply.StatusCode() == 200:
					receivedBYE = true
				case cseq == inviteCSeq && reply.StatusCode() == 100:
					continue
				case cseq == inviteCSeq && reply.StatusCode() == tc.wantFinal:
					if len(inviteFinal) != 0 && !bytes.Equal(inviteFinal, wire) {
						t.Fatalf("replayed terminal modification reply changed: %q", wire)
					}
					inviteFinal = wire
				default:
					t.Fatalf("unexpected SIP after peer BYE: %q", wire)
				}
				index, field, present := reply.FindHeaderByType(sip.HeaderVia, 0)
				row, valid := field.Via()
				branch, branched := row.Branch()
				wantBranch := "z9hG4bK-tcp-pending-modification"
				if cseq == byeCSeq {
					wantBranch = "z9hG4bK-tcp-ending-bye"
				}
				if !present || !valid || !branched || string(branch) != wantBranch {
					t.Fatalf("reply Via[%d] branch = %q, want %q", index, branch, wantBranch)
				}
			}
			final := parseDescriptionMessage(t, inviteFinal)
			if tc.executed {
				requireReinviteSDP(t, final, reinviteChangedAnswer)
				peer.write(t, sessionWireACK(target, address, "TCP", to, sequence, ""))
			} else {
				sessionBody(t, final, "")
				peer.write(t, sessionWireDialogRequest(initial, target, "ACK", via, to, sequence))
			}
			if state := sessionEvent(t, acked); state != tc.wantACK {
				t.Fatalf("terminal modification ACK state = %v, want %v", state, tc.wantACK)
			}
			sessionState(t, states, invite.Confirmed, invite.Disconnected)
			if info := session.Info(); info.Participating {
				t.Fatalf("terminated session kept participating: %+v", info)
			}
			local, remote := session.Descriptions()
			requireDescription(t, local, []byte(sessionAnswer))
			requireDescription(t, remote, []byte(fullDescription))
			sessionNoEvent(t, exchanges)
			peer.quiet(t, t1+25*time.Millisecond)
		})
	}
}
