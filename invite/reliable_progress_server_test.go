package invite_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func readPRACKFinal(t *testing.T, f *reliableProgressServer, sequence, code int, repeat []byte) ([]byte, *sip.Message) {
	t.Helper()
	cseq := fmt.Sprintf("%d PRACK", sequence)
	deadline := time.Now().Add(sessionTestWait)
	for {
		wire, reply := sessionUDPReadUntil(t, f.peer, deadline)
		if len(repeat) != 0 && bytes.Equal(wire, repeat) {
			continue
		}
		if reply.StatusCode() != code || sessionHeader(reply, "CSeq") != cseq {
			t.Fatalf("PRACK final = %q, want %d %s", wire, code, cseq)
		}
		return wire, reply
	}
}

func TestReliableProgressServerMatchesAndSerializesPRACK(t *testing.T) {
	refused := make(chan uint32, 8)
	f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		invite.SessionOptions{
			Reliability: invite.ReliabilitySupported,
			OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
				if info := tx.Info(); event.Kind == sipforge.TransactionTransmit && event.StatusCode == 481 &&
					string(info.Method.Token()) == "PRACK" {
					refused <- info.CSeq
				}
			},
		},
		"Supported: 100rel\r\nRequire: 100rel\r\n", fullDescription)
	f.respond(t, 180, nil)
	first, original, sequence := f.readInitialProgress(t, 180, true)
	if sequence > 2147483647 {
		t.Fatalf("first RSeq %d exceeds initial range", sequence)
	}
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	f.respond(t, 183, nil)
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)

	rack := reliableRAck(sequence, f.initial)
	seq := sessionRequestSequence + 1
	for _, tc := range []struct {
		rack, name string
		code       int
		otherTag   bool
	}{
		{name: "missing", code: 400},
		{rack: fmt.Sprintf("%d %d INVITE", sequence+1, sessionRequestSequence), name: "rseq", code: 481},
		{rack: fmt.Sprintf("%d %d INVITE", sequence, sessionRequestSequence+1), name: "cseq", code: 481},
		{rack: fmt.Sprintf("%d %d invite", sequence, sessionRequestSequence), name: "method", code: 481},
		{rack: rack, name: "wrong-dialog", code: 481, otherTag: true},
	} {
		stale := f.prack(seq, tc.name, tc.rack, "")
		if tc.otherTag {
			stale = bytes.Replace(stale, []byte("To: "+f.local), []byte("To: <sip:callee@example.test>;tag=other-dialog"), 1)
		}
		f.send(t, stale)
		readPRACKFinal(t, f, seq, tc.code, first)
		seq++
	}
	repeat, _, _ := f.readInitialProgress(t, 180, true)
	if !bytes.Equal(first, repeat) {
		t.Fatal("invalid PRACK changed outstanding response replay")
	}

	matching := f.prack(seq, "match", rack, "")
	f.send(t, matching)
	var prackFinal []byte
	var second *sip.Message
	deadline := time.Now().Add(sessionTestWait)
	for second == nil || prackFinal == nil {
		wire, message := sessionUDPReadUntil(t, f.peer, deadline)
		switch {
		case message.StatusCode() == 200 && sessionHeader(message, "CSeq") == fmt.Sprintf("%d PRACK", seq):
			prackFinal = wire
			sessionBody(t, message, "")
		case message.StatusCode() == 183 && sessionHeader(message, "CSeq") == sessionHeader(f.initial, "CSeq"):
			second = message
		case bytes.Equal(first, wire):
			continue
		default:
			t.Fatalf("unexpected SIP after matching PRACK: %q", wire)
		}
	}
	next := requireReliableProgressField(t, second, true)
	if next != sequence+1 || sessionHeader(second, "To") != sessionHeader(original, "To") {
		t.Fatalf("second response RSeq %d or dialog %q does not follow %d on %q", next, sessionHeader(second, "To"), sequence, f.local)
	}
	f.send(t, matching)
	duplicate, _ := readPRACKFinal(t, f, seq, 200, nil)
	if !bytes.Equal(prackFinal, duplicate) {
		t.Fatal("same PRACK transaction did not replay its exact 200")
	}
	f.send(t, f.prack(seq+1, "same-rack-fresh-transaction", rack, ""))
	readPRACKFinal(t, f, seq+1, 481, nil)
	// The datagram can arrive before the local write releases the direction.
	for sessionEvent(t, refused) != uint32(seq+1) {
	}

	// A bodyless reliable provisional does not gate the final. ACK the
	// INVITE before PRACK-ing the still outstanding reliable response.
	f.respond(t, 200, pionDescription(t, []byte(sessionAnswer)))
	_, final := sessionUDPRead(t, f.peer)
	if final.StatusCode() != 200 || sessionHeader(final, "CSeq") != sessionHeader(f.initial, "CSeq") {
		t.Fatalf("bodyless progress blocked the INVITE final: %+v", final)
	}
	requireReinviteSDP(t, final, sessionAnswer)
	sessionState(t, f.states, invite.Early, invite.Connecting)
	f.ackInitial(t)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	if draft, err := f.session.PrepareResponse(180, "", nil); err == nil {
		if _, _, err := f.session.SendResponse(t.Context(), draft); err != nil {
			draft.Release()
		}
	}
	f.send(t, f.prack(seq+2, "late-prack", reliableRAck(next, f.initial), ""))
	readPRACKFinal(t, f, seq+2, 200, nil)
	sessionUDPQuiet(t, f.peer, 180*time.Millisecond)
	sessionNoEvent(t, f.states)
}

func TestReliableProgressServerGatesFinalUntilReliableSDPAcknowledged(t *testing.T) {
	for _, offered := range []bool{false, true} {
		t.Run(fmt.Sprintf("offered=%t", offered), func(t *testing.T) {
			var inviteOffer, reliableSDP, answer string
			if offered {
				inviteOffer, reliableSDP = fullDescription, sessionAnswer
			} else {
				reliableSDP, answer = fullDescription, sessionAnswer
			}
			f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 160 * time.Millisecond},
				invite.SessionOptions{Reliability: invite.ReliabilityRequired}, "Supported: 100rel\r\n", inviteOffer)
			f.respond(t, 183, pionDescription(t, []byte(reliableSDP)))
			provisionalWire, provisional, rseq := f.readInitialProgress(t, 183, true)
			requireReinviteSDP(t, provisional, reliableSDP)
			sessionState(t, f.states, invite.Null, invite.Incoming)
			sessionState(t, f.states, invite.Incoming, invite.Early)
			f.respond(t, 200, nil)
			sessionUDPQuiet(t, f.peer, 30*time.Millisecond)
			if f.session.Info().State != invite.Early {
				t.Fatalf("queued INVITE success changed state before PRACK: %+v", f.session.Info())
			}

			seq := sessionRequestSequence + 1
			if !offered {
				f.send(t, f.prack(seq, "missing-answer", reliableRAck(rseq, f.initial), ""))
				readPRACKFinal(t, f, seq, 488, provisionalWire)
				if f.session.Info().State != invite.Early {
					t.Fatal("PRACK with a missing SDP answer released the gated INVITE")
				}
				seq++
			}
			f.send(t, f.prack(seq, "acknowledge-reliable-media", reliableRAck(rseq, f.initial), answer))
			want := map[string]bool{
				fmt.Sprintf("%d PRACK", seq):     false,
				sessionHeader(f.initial, "CSeq"): false,
			}
			deadline := time.Now().Add(sessionTestWait)
			for range 2 {
				wire, result := sessionUDPReadUntil(t, f.peer, deadline)
				cseq := sessionHeader(result, "CSeq")
				seen, expected := want[cseq]
				if seen || !expected || result.StatusCode() != 200 {
					t.Fatalf("gated finals delivered unexpected SIP: %q", wire)
				}
				want[cseq] = true
				sessionBody(t, result, "")
			}
			sessionState(t, f.states, invite.Early, invite.Connecting)
			f.ackInitial(t)
			sessionState(t, f.states, invite.Connecting, invite.Confirmed)
			local, remote := f.session.Descriptions()
			requireDescription(t, local, []byte(reliableSDP))
			if offered {
				requireDescription(t, remote, []byte(inviteOffer))
			} else {
				requireDescription(t, remote, []byte(answer))
			}
		})
	}
}

func TestReliableProgressServerAnswersNewOfferInPRACK(t *testing.T) {
	offers := make(chan *sdp.SessionDescription, 4)
	f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 160 * time.Millisecond},
		invite.SessionOptions{
			Reliability: invite.ReliabilityRequired,
			OnOffer:     func(_ *invite.Session, offer *sdp.SessionDescription) { offers <- offer },
		}, "Supported: 100rel\r\n", fullDescription)
	requireDescription(t, sessionEvent(t, offers), []byte(fullDescription))
	f.respond(t, 183, pionDescription(t, []byte(sessionAnswer)))
	original, _, rseq := f.readInitialProgress(t, 183, true)
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	seq := sessionRequestSequence + 1
	f.send(t, f.prack(seq, "prack-with-fresh-offer", reliableRAck(rseq, f.initial), string(marshalDescription(t, pionDescription(t, []byte(reinviteChangedOffer))))))
	requireDescription(t, sessionEvent(t, offers), []byte(reinviteChangedOffer))
	if err := f.session.SetAnswer(pionDescription(t, []byte(reinviteChangedAnswer))); err != nil {
		t.Fatal(err)
	}
	_, confirmedOffer := readPRACKFinal(t, f, seq, 200, original)
	requireReinviteSDP(t, confirmedOffer, reinviteChangedAnswer)
	if f.session.Info().State != invite.Early {
		t.Fatalf("PRACK confirmed the INVITE session: %+v", f.session.Info())
	}
	sessionNoEvent(t, f.states)
	f.respond(t, 200, nil)
	_, final := sessionUDPRead(t, f.peer)
	if final.StatusCode() != 200 || sessionHeader(final, "CSeq") != sessionHeader(f.initial, "CSeq") {
		t.Fatalf("unexpected INVITE final: %+v", final)
	}
	sessionBody(t, final, "")
	sessionState(t, f.states, invite.Early, invite.Connecting)
	f.ackInitial(t)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	local, remote := f.session.Descriptions()
	requireDescription(t, local, []byte(reinviteChangedAnswer))
	requireDescription(t, remote, []byte(reinviteChangedOffer))
}

func TestReliableProgressTimeoutAndCancelStopReplay(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", cancel), func(t *testing.T) {
			const t1 = 24 * time.Millisecond
			f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: t1, T2: 36 * time.Millisecond},
				invite.SessionOptions{Reliability: invite.ReliabilityRequired}, "Supported: 100rel\r\n", fullDescription)
			before := time.Now()
			f.respond(t, 183, pionDescription(t, []byte(sessionAnswer)))
			first, _, _ := f.readInitialProgress(t, 183, true)
			sessionState(t, f.states, invite.Null, invite.Incoming)
			sessionState(t, f.states, invite.Incoming, invite.Early)

			expected, cancelOK := 504, !cancel
			if cancel {
				expected = 487
				f.send(t, sessionWireDialogRequest(f.initial, f.target, "CANCEL", sessionHeader(f.initial, "Via"),
					sessionHeader(f.initial, "To"), sessionRequestSequence))
			}
			var final *sip.Message
			repeats := 0
			deadline := before.Add(3 * time.Second)
			for final == nil || !cancelOK {
				wire, reply := sessionUDPReadUntil(t, f.peer, deadline)
				switch {
				case bytes.Equal(first, wire):
					repeats++
				case cancel && reply.StatusCode() == 200 && strings.HasSuffix(sessionHeader(reply, "CSeq"), " CANCEL"):
					cancelOK = true
				case reply.StatusCode() == expected && sessionHeader(reply, "CSeq") == sessionHeader(f.initial, "CSeq"):
					final = reply
				default:
					t.Fatalf("unexpected message with outstanding reliable progress %q", wire)
				}
			}
			if !cancel && (repeats < 4 || repeats > 6 || time.Since(before)+5*time.Millisecond < 64*t1) {
				t.Fatalf("missing PRACK timeout after %v and %d repeats, want 64*T1 and uncapped exponential schedule", time.Since(before), repeats)
			}
			f.send(t, sessionWireDialogRequest(f.initial, f.target, "ACK", sessionHeader(f.initial, "Via"),
				sessionHeader(final, "To"), sessionRequestSequence))
			if event := sessionState(t, f.states, invite.Early, invite.Disconnected); event.Cause.Code != expected {
				t.Fatalf("termination cause = %+v, want %d", event.Cause, expected)
			}
			sessionUDPQuiet(t, f.peer, 3*t1)
		})
	}
}

func TestReliableProgressServerNegotiatesReinviteOnExistingDialog(t *testing.T) {
	controls := make(chan invite.ReinviteEvent, 4)
	acks := make(chan struct{}, 4)
	const sequence = sessionRequestSequence + 1
	f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 180 * time.Millisecond},
		invite.SessionOptions{
			Reliability: invite.ReliabilityRequired,
			OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
				controls <- event
				return invite.ReinviteManual
			},
			OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
				if isReinviteAcceptedACK(tx, event, sequence) {
					acks <- struct{}{}
				}
			},
		}, "Supported: 100rel\r\n", fullDescription)
	f.respond(t, 200, pionDescription(t, []byte(sessionAnswer)))
	_, initial := sessionUDPRead(t, f.peer)
	if initial.StatusCode() != 200 {
		t.Fatalf("initial final = %d, want 200", initial.StatusCode())
	}
	f.local = sessionHeader(initial, "To")
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.ackInitial(t)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	requireReinviteSuccessfulMedia(t, f.media)
	identity := f.session.Info().Dialog

	confirmed := &reinviteFixture{
		session: f.session, transport: f.transport, peer: f.peer, target: f.target,
		dialog: sessionHeader(f.initial, "Call-ID"), local: f.local, remote: sessionHeader(f.initial, "From"),
	}
	request := confirmed.request("INVITE", "reliable-reinvite", sequence,
		"Supported: 100rel\r\nContact: <"+f.peerContact+">\r\n"+sdpField, []byte(reinviteChangedOffer))
	f.send(t, request)
	control := sessionEvent(t, controls)
	if control.CSeq != sequence {
		t.Fatalf("modification CSeq = %d, want %d", control.CSeq, sequence)
	}
	requireDescription(t, control.Offer, []byte(reinviteChangedOffer))
	confirmed.answer(t, 183, "Session Progress", pionDescription(t, []byte(reinviteChangedAnswer)))
	provisional, progress := confirmed.response(t, sequence, 183)
	rseq := requireReliableProgressField(t, progress, true)
	requireReinviteSDP(t, progress, reinviteChangedAnswer)
	confirmed.answer(t, 200, "OK", nil)
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)

	inviteCSeq := fmt.Sprintf("%d INVITE", sequence)
	prackCSeq := fmt.Sprintf("%d PRACK", sequence+1)
	f.send(t, f.prack(sequence+1, "reliable-reinvite-prack", fmt.Sprintf("%d %s", rseq, inviteCSeq), ""))
	expected := map[string]bool{inviteCSeq: false, prackCSeq: false}
	deadline := time.Now().Add(sessionTestWait)
	for pending := 2; pending != 0; {
		wire, result := sessionUDPReadUntil(t, f.peer, deadline)
		if bytes.Equal(wire, provisional) {
			continue
		}
		cseq := sessionHeader(result, "CSeq")
		seen, ok := expected[cseq]
		if !ok || seen || result.StatusCode() != 200 {
			t.Fatalf("unexpected SIP after re-INVITE PRACK: %q", wire)
		}
		expected[cseq] = true
		pending--
		sessionBody(t, result, "")
	}
	f.send(t, confirmed.request("ACK", "reliable-reinvite-ack", sequence, "", nil))
	sessionEvent(t, acks)
	if info := f.session.Info(); info.State != invite.Confirmed || info.Dialog != identity {
		t.Fatalf("re-INVITE changed established dialog: %+v", info)
	}
	local, remote := f.session.Descriptions()
	requireDescription(t, local, []byte(reinviteChangedAnswer))
	requireDescription(t, remote, []byte(reinviteChangedOffer))
	sessionNoEvent(t, f.states)
}
