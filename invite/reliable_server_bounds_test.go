package invite_test

import (
	"bytes"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
)

func TestReliableProgressServerBoundsDeferredDraftOwnership(t *testing.T) {
	f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		invite.SessionOptions{Reliability: invite.ReliabilitySupported},
		"Supported: 100rel\r\nRequire: 100rel\r\n", fullDescription)
	f.respond(t, 180, nil)
	f.readInitialProgress(t, 180, true)
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	for range 8 {
		out, err := f.session.PrepareResponse(183, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, queued, err := f.session.SendResponse(t.Context(), out); err != nil || !queued || out.Message() != nil {
			if out.Message() != nil {
				out.Release()
			}
			t.Fatalf("deferred draft queued=%t, err=%v, ownership was not transferred", queued, err)
		}
	}
	out, err := f.session.PrepareResponse(183, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Release()
	if _, queued, err := f.session.SendResponse(t.Context(), out); !errors.Is(err, sipforge.ErrEndpointCapacity) || queued || out.Message() == nil {
		t.Fatalf("queue overflow queued=%t, err=%v, message=%v", queued, err, out.Message())
	}
	f.respond(t, 488, nil)
	f.readInitialProgress(t, 488, false)
	sessionState(t, f.states, invite.Early, invite.Disconnected)
}

func TestReliableProgressServerRetriesDeferredDraftAfterCapacityFailure(t *testing.T) {
	f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 75 * time.Millisecond},
		invite.SessionOptions{Reliability: invite.ReliabilitySupported},
		"Supported: 100rel\r\nRequire: 100rel\r\n", fullDescription)
	f.respond(t, 180, nil)
	first, _, seq := f.readInitialProgress(t, 180, true)
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	dialog := f.session.Dialog()
	defer dialog.Release()
	var vetoed atomic.Bool
	if _, err := dialog.Endpoint().RegisterModule(sipforge.Module{
		Name: "reliable-progress-test-write-capacity",
		TransmitResponse: func(out *sipforge.SendContext) error {
			if out.Message().StatusCode() == 183 && vetoed.CompareAndSwap(false, true) {
				return sipforge.ErrEndpointCapacity
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	f.respond(t, 183, nil)
	f.send(t, f.prack(sessionRequestSequence+1, "settle-before-retry", reliableRAck(seq, f.initial), ""))
	var progress, prack bool
	deadline := time.Now().Add(sessionTestWait)
	for !progress || !prack {
		wire, reply := sessionUDPReadUntil(t, f.peer, deadline)
		switch {
		case bytes.Equal(first, wire):
			continue
		case reply.StatusCode() == 183 && sessionHeader(reply, "CSeq") == sessionHeader(f.initial, "CSeq"):
			if got := requireReliableProgressField(t, reply, true); got != seq+1 {
				t.Fatalf("retried draft RSeq = %d, want %d", got, seq+1)
			}
			progress = true
		case reply.StatusCode() == 200:
			prack = true
		default:
			t.Fatalf("unexpected response after PRACK: %q", wire)
		}
	}
	if !vetoed.Load() {
		t.Fatal("deferred draft did not encounter the injected capacity failure")
	}
}

func TestReliableProgressServerOfferlessQueueDoesNotGateFinalOnBodylessProgress(t *testing.T) {
	f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		invite.SessionOptions{Reliability: invite.ReliabilityRequired}, "Supported: 100rel\r\n", "")
	f.respond(t, 183, pionDescription(t, []byte(fullDescription)))
	first, _, seq := f.readInitialProgress(t, 183, true)
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	f.respond(t, 180, nil)
	f.respond(t, 200, nil)
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)

	requestSequence := sessionRequestSequence + 1
	f.send(t, f.prack(requestSequence, "answer-first-offer", reliableRAck(seq, f.initial), sessionAnswer))
	seen := map[string]bool{}
	for len(seen) < 3 {
		wire, reply := sessionUDPRead(t, f.peer)
		if bytes.Equal(wire, first) {
			continue
		}
		cseq := sessionHeader(reply, "CSeq")
		status := reply.StatusCode()
		switch {
		case cseq == sessionHeader(f.initial, "CSeq") && status == 180:
			if got := requireReliableProgressField(t, reply, true); got != seq+1 {
				t.Fatalf("queued bodyless response RSeq = %d, want %d", got, seq+1)
			}
			seen["provisional"] = true
		case cseq == sessionHeader(f.initial, "CSeq") && status == 200:
			seen["invite"] = true
		case cseq == fmt.Sprintf("%d PRACK", requestSequence) && status == 200:
			seen["prack"] = true
		default:
			t.Fatalf("unexpected SIP after PRACK: %q", wire)
		}
		sessionBody(t, reply, "")
	}
	sessionState(t, f.states, invite.Early, invite.Connecting)
	f.ackInitial(t)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	f.send(t, f.prack(requestSequence+1, "late-bodyless-prack", reliableRAck(seq+1, f.initial), ""))
	readPRACKFinal(t, f, requestSequence+1, 200, nil)
}

func TestReliableProgressServerExecutedOfferlessReinviteSurvivesCancel(t *testing.T) {
	controls := make(chan invite.ReinviteEvent, 1)
	const sequence = sessionRequestSequence + 1
	f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, invite.SessionOptions{
		Reliability: invite.ReliabilityRequired,
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			controls <- event
			return invite.ReinviteManual
		},
	}, "Supported: 100rel\r\n", fullDescription)
	f.respond(t, 200, pionDescription(t, []byte(sessionAnswer)))
	_, initial := sessionUDPRead(t, f.peer)
	f.local = sessionHeader(initial, "To")
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.ackInitial(t)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	requireReinviteSuccessfulMedia(t, f.media)

	confirmed := &reinviteFixture{
		session: f.session, transport: f.transport, peer: f.peer, target: f.target,
		dialog: sessionHeader(f.initial, "Call-ID"), local: f.local, remote: sessionHeader(f.initial, "From"),
	}
	const branch = "reliable-reinvite-executed"
	f.send(t, confirmed.request("INVITE", branch, sequence, "Supported: 100rel\r\nContact: <"+f.peerContact+">\r\n", nil))
	if ev := sessionEvent(t, controls); ev.CSeq != sequence || ev.Offer != nil {
		t.Fatalf("offerless re-INVITE callback = %+v", ev)
	}
	confirmed.answer(t, 183, "", pionDescription(t, []byte(reinviteChangedOffer)))
	first, progress := confirmed.response(t, sequence, 183)
	rseq := requireReliableProgressField(t, progress, true)
	f.send(t, f.prack(sequence+1, "reliable-reinvite-answer", fmt.Sprintf("%d %d INVITE", rseq, sequence), reinviteChangedAnswer))
	readPRACKFinal(t, f, sequence+1, 200, first)
	f.send(t, confirmed.request("CANCEL", branch, sequence, "", nil))
	finals := map[string]bool{}
	for len(finals) < 2 {
		wire, reply := sessionUDPRead(t, f.peer)
		if bytes.Equal(wire, first) {
			continue
		}
		cseq := sessionHeader(reply, "CSeq")
		if reply.StatusCode() != 200 || (cseq != fmt.Sprintf("%d INVITE", sequence) && cseq != fmt.Sprintf("%d CANCEL", sequence)) {
			t.Fatalf("unexpected SIP after executed re-INVITE CANCEL: %q", wire)
		}
		sessionBody(t, reply, "")
		finals[cseq] = true
	}
	f.send(t, confirmed.request("ACK", "ack-reliable-reinvite", sequence, "", nil))
	confirmed.checkMedia(t, reinviteChangedOffer, reinviteChangedAnswer)
}

func TestReliableProgressServerMatchingPRACKKeepsTransactionOnCapacityFailure(t *testing.T) {
	f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 75 * time.Millisecond},
		invite.SessionOptions{Reliability: invite.ReliabilitySupported},
		"Supported: 100rel\r\nRequire: 100rel\r\n", fullDescription)
	f.respond(t, 180, nil)
	first, _, seq := f.readInitialProgress(t, 180, true)
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	dialog := f.session.Dialog()
	defer dialog.Release()
	veto := make(chan struct{})
	var rejected atomic.Bool
	const sequence = sessionRequestSequence + 1
	wantedCSeq := fmt.Sprintf("%d PRACK", sequence)
	if _, err := dialog.Endpoint().RegisterModule(sipforge.Module{
		Name: "reliable-prack-test-write-capacity",
		TransmitResponse: func(out *sipforge.SendContext) error {
			if out.Message().StatusCode() == 200 && sessionHeader(out.Message(), "CSeq") == wantedCSeq &&
				rejected.CompareAndSwap(false, true) {
				close(veto)
				return sipforge.ErrEndpointCapacity
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	rack := reliableRAck(seq, f.initial)
	prack := f.prack(sequence, "matching-prack-retries", rack, "")
	f.send(t, prack)
	sessionEvent(t, veto)
	f.send(t, prack)
	wire, _ := readPRACKFinal(t, f, sequence, 200, first)
	f.send(t, prack)
	replay, _ := readPRACKFinal(t, f, sequence, 200, nil)
	if !bytes.Equal(wire, replay) {
		t.Fatalf("same PRACK transaction changed its cached reply: %q, want %q", replay, wire)
	}
	f.send(t, f.prack(sequence+1, "already-acknowledged-tuple", rack, ""))
	readPRACKFinal(t, f, sequence+1, 481, nil)
}
