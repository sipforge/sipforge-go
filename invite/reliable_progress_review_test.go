package invite_test

import (
	"bytes"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const reliableReviewBranch = "reliable-review-invite"

type reliableReviewExchange struct {
	server       *reliableProgressServer
	dialog       *reinviteFixture
	invitation   *sip.Message
	sequence     int
	receivedACK  chan struct{}
	sentPRACK200 chan uint32
	sentPRACK481 chan uint32
}

func startReliableReviewExchange(t *testing.T, timers sipforge.TransactionTimers, modification bool, body string) *reliableReviewExchange {
	t.Helper()
	f := &reliableReviewExchange{
		sequence: sessionRequestSequence, receivedACK: make(chan struct{}, 4),
		sentPRACK200: make(chan uint32, 4), sentPRACK481: make(chan uint32, 4),
	}
	if modification {
		f.sequence++
	}
	controls := make(chan invite.ReinviteEvent, 4)
	options := invite.SessionOptions{
		Reliability: invite.ReliabilityRequired,
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			controls <- event
			return invite.ReinviteManual
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if isReinviteAcceptedACK(tx, event, uint32(f.sequence)) {
				f.receivedACK <- struct{}{}
			}
			info := tx.Info()
			if string(info.Method.Token()) == "PRACK" && event.Kind == sipforge.TransactionTransmit {
				switch event.StatusCode {
				case 200:
					f.sentPRACK200 <- info.CSeq
				case 481:
					f.sentPRACK481 <- info.CSeq
				}
			}
		},
	}
	initialOffer := body
	if modification {
		initialOffer = fullDescription
	}
	server := newReliableProgressServer(t, timers, options, "Supported: 100rel\r\n", initialOffer)
	f.server, f.invitation = server, server.initial
	if !modification {
		return f
	}
	server.respond(t, 200, pionDescription(t, []byte(sessionAnswer)))
	_, success := sessionUDPRead(t, server.peer)
	if success.StatusCode() != 200 {
		t.Fatalf("initial final = %d, want 200", success.StatusCode())
	}
	server.local = sessionHeader(success, "To")
	sessionState(t, server.states, invite.Null, invite.Connecting)
	server.ackInitial(t)
	sessionState(t, server.states, invite.Connecting, invite.Confirmed)
	requireReinviteSuccessfulMedia(t, server.media)
	f.dialog = &reinviteFixture{
		session: server.session, transport: server.transport, peer: server.peer, target: server.target,
		dialog: sessionHeader(server.initial, "Call-ID"), local: server.local, remote: sessionHeader(server.initial, "From"),
	}
	fields := "Supported: 100rel\r\nContact: <" + server.peerContact + ">\r\n"
	if body != "" {
		fields += sdpField
		body = string(marshalDescription(t, pionDescription(t, []byte(body))))
	}
	request := f.dialog.request("INVITE", reliableReviewBranch, f.sequence, fields, []byte(body))
	f.invitation = parseDescriptionMessage(t, request)
	server.send(t, request)
	event := sessionEvent(t, controls)
	if event.CSeq != uint32(f.sequence) {
		t.Fatalf("re-INVITE response-control CSeq = %d, want %d", event.CSeq, f.sequence)
	}
	switch {
	case body == "" && event.Offer != nil:
		t.Fatal("bodyless re-INVITE presented an offer")
	case body != "":
		requireDescription(t, event.Offer, []byte(body))
	}
	return f
}

func (f *reliableReviewExchange) respond(t *testing.T, code int, description *sdp.SessionDescription) {
	t.Helper()
	if f.dialog == nil {
		f.server.respond(t, code, description)
		return
	}
	f.dialog.answer(t, code, sip.DefaultReasonPhrase(code), description)
}

func (f *reliableReviewExchange) firstProgress(t *testing.T, code int) ([]byte, *sip.Message, uint32) {
	t.Helper()
	if f.dialog == nil {
		wire, reply, seq := f.server.readInitialProgress(t, code, true)
		sessionState(t, f.server.states, invite.Null, invite.Incoming)
		sessionState(t, f.server.states, invite.Incoming, invite.Early)
		return wire, reply, seq
	}
	wire, reply := f.dialog.response(t, f.sequence, code)
	return wire, reply, requireReliableProgressField(t, reply, true)
}

func (f *reliableReviewExchange) ackSuccess(t *testing.T) {
	t.Helper()
	if f.dialog == nil {
		sessionState(t, f.server.states, invite.Early, invite.Connecting)
		f.server.ackInitial(t)
		sessionState(t, f.server.states, invite.Connecting, invite.Confirmed)
		return
	}
	f.server.send(t, f.dialog.request("ACK", "reliable-review-success-ack", f.sequence, "", nil))
	sessionEvent(t, f.receivedACK)
	sessionNoEvent(t, f.server.states)
}

func TestReliableProgressOfferlessQueueLetsBodylessProgressPrecedeFinal(t *testing.T) {
	for _, modify := range []bool{false, true} {
		t.Run(fmt.Sprintf("reinvite=%t", modify), func(t *testing.T) {
			f := startReliableReviewExchange(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, modify, "")
			offer, answer := fullDescription, sessionAnswer
			if modify {
				offer, answer = reinviteChangedOffer, reinviteChangedAnswer
			}
			f.respond(t, 183, pionDescription(t, []byte(offer)))
			first, original, firstRSeq := f.firstProgress(t, 183)
			requireReinviteSDP(t, original, offer)
			f.respond(t, 180, nil)
			f.respond(t, 200, nil)
			sessionUDPQuiet(t, f.server.peer, 25*time.Millisecond)

			firstPRACK := f.sequence + 1
			f.server.send(t, f.server.prack(firstPRACK, "reliable-review-answer", reliableRAck(firstRSeq, f.invitation),
				string(marshalDescription(t, pionDescription(t, []byte(answer))))))
			wantPRACK := fmt.Sprintf("%d PRACK", firstPRACK)
			wantInvite := sessionHeader(f.invitation, "CSeq")
			done := false
			var progress, final []byte
			deadline := time.Now().Add(sessionTestWait)
			for !done || progress == nil || final == nil {
				wire, reply := sessionUDPReadUntil(t, f.server.peer, deadline)
				if bytes.Equal(wire, first) || bytes.Equal(wire, progress) || bytes.Equal(wire, final) {
					continue
				}
				stat, seq := reply.StatusCode(), sessionHeader(reply, "CSeq")
				switch {
				case seq == wantPRACK && stat == 200 && !done:
					done = true
				case seq == wantInvite && stat == 180 && progress == nil && final == nil:
					if got := requireReliableProgressField(t, reply, true); got != firstRSeq+1 || sessionHeader(reply, "To") != f.server.local {
						t.Fatalf("bodyless 180 RSeq = %d, To = %q", got, sessionHeader(reply, "To"))
					}
					progress = wire
				case seq == wantInvite && stat == 200 && progress != nil && final == nil:
					requireReliableProgressField(t, reply, false)
					final = wire
				default:
					t.Fatalf("unexpected SIP while settling queued responses: %q", wire)
				}
				sessionBody(t, reply, "")
			}
			if seq := sessionEvent(t, f.sentPRACK200); seq != uint32(firstPRACK) {
				t.Fatalf("PRACK success CSeq = %d, want %d", seq, firstPRACK)
			}
			f.ackSuccess(t)

			f.server.send(t, f.server.prack(firstPRACK+1, "reliable-review-late-prack", reliableRAck(firstRSeq+1, f.invitation), ""))
			_, reply := readPRACKFinal(t, f.server, firstPRACK+1, 200, nil)
			sessionBody(t, reply, "")
			local, remote := f.server.session.Descriptions()
			requireDescription(t, local, []byte(offer))
			requireDescription(t, remote, []byte(answer))
			if f.server.session.Info().State != invite.Confirmed {
				t.Fatalf("late PRACK changed confirmed dialog: %+v", f.server.session.Info())
			}
			sessionNoEvent(t, f.server.states)
		})
	}
}

func TestReliableProgressExecutedOfferedReinviteSurvivesCancelOrBodylessTimeout(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", cancel), func(t *testing.T) {
			const t1 = 24 * time.Millisecond
			f := startReliableReviewExchange(t, sipforge.TransactionTimers{T1: t1, T2: 36 * time.Millisecond}, true, reinviteChangedOffer)
			f.respond(t, 183, pionDescription(t, []byte(reinviteChangedAnswer)))
			first, provisional, rseq := f.firstProgress(t, 183)
			requireReinviteSDP(t, provisional, reinviteChangedAnswer)
			preview := sessionEvent(t, f.server.media)
			if preview.Err != nil || !preview.Preview {
				t.Fatalf("reliable 183 preview = %+v", preview)
			}
			prackSeq := f.sequence + 1
			f.server.send(t, f.server.prack(prackSeq, "reliable-review-committed", reliableRAck(rseq, f.invitation), ""))
			_, reply := readPRACKFinal(t, f.server, prackSeq, 200, first)
			sessionBody(t, reply, "")
			if seq := sessionEvent(t, f.sentPRACK200); seq != uint32(prackSeq) {
				t.Fatalf("PRACK success CSeq = %d, want %d", seq, prackSeq)
			}
			requireReinviteSuccessfulMedia(t, f.server.media)
			f.dialog.checkMedia(t, reinviteChangedAnswer, reinviteChangedOffer)

			cancelOK := !cancel
			var bodyless []byte
			before := time.Now()
			if cancel {
				f.server.send(t, f.dialog.request("CANCEL", reliableReviewBranch, f.sequence, "", nil))
			} else {
				f.respond(t, 180, nil)
				var progress *sip.Message
				bodyless, progress, _ = f.firstProgress(t, 180)
				sessionBody(t, progress, "")
			}
			inviteCSeq := sessionHeader(f.invitation, "CSeq")
			cancelCSeq := fmt.Sprintf("%d CANCEL", f.sequence)
			final, repeats := false, 0
			deadline := before.Add(sessionTestWait)
			for !final || !cancelOK {
				wire, result := sessionUDPReadUntil(t, f.server.peer, deadline)
				sequence := sessionHeader(result, "CSeq")
				switch {
				case len(bodyless) != 0 && bytes.Equal(wire, bodyless):
					repeats++
				case cancel && sequence == cancelCSeq && result.StatusCode() == 200:
					cancelOK = true
					sessionBody(t, result, "")
				case sequence == inviteCSeq && result.StatusCode() == 200:
					final = true
					sessionBody(t, result, "")
				default:
					t.Fatalf("completed reliable SDP ended with unexpected SIP: %q", wire)
				}
			}
			if !cancel && (repeats < 4 || repeats > 6 || time.Since(before)+5*time.Millisecond < 64*t1) {
				t.Fatalf("post-execution final elapsed %v with %d repeats, want original 64*T1", time.Since(before), repeats)
			}
			f.ackSuccess(t)
			f.dialog.checkMedia(t, reinviteChangedAnswer, reinviteChangedOffer)
			sessionNoEvent(t, f.server.media)
		})
	}
}

func TestReliableProgressRejectsPRACKBeforeProvisionalAdmission(t *testing.T) {
	f := startReliableReviewExchange(t, sipforge.TransactionTimers{T1: 160 * time.Millisecond}, false, fullDescription)
	f.respond(t, 180, nil)
	first, _, seq := f.firstProgress(t, 180)
	prackSeq := f.sequence + 1
	f.server.send(t, f.server.prack(prackSeq, "reliable-before-admission-first", reliableRAck(seq, f.invitation), ""))
	readPRACKFinal(t, f.server, prackSeq, 200, first)
	if got := sessionEvent(t, f.sentPRACK200); got != uint32(prackSeq) {
		t.Fatalf("first PRACK success CSeq = %d, want %d", got, prackSeq)
	}

	dialog := f.server.session.Dialog()
	defer dialog.Release()
	entered, unblock := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	if _, err := dialog.Endpoint().RegisterModule(sipforge.Module{
		Name: "reliable-progress-test-before-admission",
		TransmitResponse: func(out *sipforge.SendContext) error {
			if out.Message().StatusCode() == 183 && sessionHeader(out.Message(), "CSeq") == sessionHeader(f.invitation, "CSeq") {
				close(entered)
				<-unblock
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	out, err := f.server.session.PrepareResponse(183, "Session Progress", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	submission := make(chan error, 1)
	go func() {
		result, pending, err := f.server.session.SendResponse(ctx, out)
		if err != nil {
			out.Release()
		} else if !pending {
			err = result.Err
		}
		submission <- err
	}()
	sessionEvent(t, entered)

	guessed := reliableRAck(seq+1, f.invitation)
	f.server.send(t, f.server.prack(prackSeq+1, "reliable-before-admission-guessed", guessed, ""))
	readPRACKFinal(t, f.server, prackSeq+1, 481, nil)
	if got := sessionEvent(t, f.sentPRACK481); got != uint32(prackSeq+1) {
		t.Fatalf("guessed PRACK refusal CSeq = %d, want %d", got, prackSeq+1)
	}
	release()
	if err := sessionEvent(t, submission); err != nil {
		t.Fatalf("provisional after transmit hook released: %v", err)
	}
	second, _, admitted := f.server.readInitialProgress(t, 183, true)
	if admitted != seq+1 {
		t.Fatalf("admitted reliable RSeq = %d, want %d", admitted, seq+1)
	}
	f.server.send(t, f.server.prack(prackSeq+2, "reliable-before-admission-matched", guessed, ""))
	readPRACKFinal(t, f.server, prackSeq+2, 200, second)
	if got := sessionEvent(t, f.sentPRACK200); got != uint32(prackSeq+2) {
		t.Fatalf("exact PRACK success CSeq = %d, want %d", got, prackSeq+2)
	}
	sessionUDPQuiet(t, f.server.peer, 180*time.Millisecond)
	sessionNoEvent(t, f.server.states)
}
