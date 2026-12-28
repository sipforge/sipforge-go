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

func TestTrickleInfoUnreliableProgressConfirmsOnlyWillingForkWithEmptyCandidates(t *testing.T) {
	for _, answer := range []bool{false, true} {
		name := "bodyless progress"
		if answer {
			name = "progress with answer"
		}
		t.Run(name, func(t *testing.T) {
			delivered := make(chan invite.TrickleEvent, 4)
			f := startTrickleInfoClient(t, invite.SessionOptions{
				RecvInfo:  []string{trickleICEOption},
				OnTrickle: func(_ *invite.Session, event invite.TrickleEvent) { delivered <- event },
			}, false, false)
			peerSDP := ""
			if answer {
				peerSDP = string(marshalDescription(t, f.answer))
			}
			const unannouncedTag = "allow-info-only"
			f.send(t, reliableResponse(f.start, 183, unannouncedTag, f.contact, "Allow: INVITE, INFO\r\n", ""))
			sessionState(t, f.states, invite.Calling, invite.Early)
			sessionUDPQuiet(t, f.peer, 22*time.Millisecond)

			progress := reliableResponse(f.start, 183, tricklePeerTag, f.contact, trickleInviteCaps, peerSDP)
			f.remote = sessionHeader(parseDescriptionMessage(t, progress), "To")
			f.send(t, progress)
			sessionState(t, f.states, invite.Early, invite.Early)
			_, proof := readInfoRequest(t, f.reinviteFixture)
			requireOutgoingTrickleCandidates(t, proof)
			f.send(t, reliableResponse(proof, 200, "", "", "", ""))

			if answer {
				preview := sessionEvent(t, f.media)
				if !preview.Preview || preview.Err != nil {
					t.Fatalf("unreliable early answer preview = %+v", preview)
				}
				const sequence = sessionRequestSequence + 20
				fragment := trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "a", []string{tricklePeerB}, false)
				f.send(t, f.request("INFO", "early-trickle-report", sequence, trickleInfoFields, fragment))
				_, accepted := readInfoResponse(t, f.reinviteFixture, sequence, 200)
				requireTrickleInfoEmptyResponse(t, accepted)
				key := f.session.Info().Dialog
				key.RemoteTag = tricklePeerTag
				requireTrickleEvent(t, sessionEvent(t, delivered), key, "a", iceAnswerUfrag, iceAnswerPwd, tricklePeerB)
			} else {
				sessionNoEvent(t, f.media)
			}
			final := reliableResponse(f.start, 200, tricklePeerTag, f.contact, trickleInviteCaps, string(marshalDescription(t, f.answer)))
			f.send(t, final)
			sessionState(t, f.states, invite.Early, invite.Connecting)
			_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
			sessionACKIdentity(t, ack, f.start, tricklePeerTag)
			sessionState(t, f.states, invite.Connecting, invite.Confirmed)
			if answer {
				sessionNoEvent(t, f.media)
			} else {
				requireReinviteSuccessfulMedia(t, f.media)
			}
			f.checkMedia(t, string(marshalDescription(t, f.offer)), string(marshalDescription(t, f.answer)))
			sessionNoEvent(t, delivered)
		})
	}
}

func TestTrickleInfoReliableBodylessProgressStillNeedsExactPRACKAndFullAnswer(t *testing.T) {
	delivered := make(chan invite.TrickleEvent, 4)
	const reportSequence = sessionRequestSequence + 1
	const prackSequence = reportSequence + 1
	prackSent := make(chan struct{}, 2)
	offer := string(marshalDescription(t, trickleWireSDP(t, false, false, true)))
	f := startTrickleInfoServer(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond}, invite.SessionOptions{
		TrickleICE:  invite.TrickleICESupported,
		Reliability: invite.ReliabilitySupported,
		RecvInfo:    []string{trickleICEOption},
		OnTrickle:   func(_ *invite.Session, event invite.TrickleEvent) { delivered <- event },
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if info := tx.Info(); info.Role == sipforge.TransactionServer && string(info.Method.Token()) == "PRACK" && info.CSeq == prackSequence &&
				event.Kind == sipforge.TransactionTransmit && event.StatusCode == 200 {
				prackSent <- struct{}{}
			}
		},
	}, "Require: 100rel\r\n"+trickleInviteCaps, offer)
	f.respond(t, 183, nil)
	first, provisional, rseq := f.readInitialProgress(t, 183, true)
	requireTrickleRows(t, provisional, trickleICEOption)
	sessionBody(t, provisional, "")
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	wireFixture := trickleServerDialog(f)
	fragment := trickleRawFragment(iceOfferUfrag, iceOfferPwd, "a", []string{trickleLocalA, trickleLocalB}, false)
	f.send(t, wireFixture.request("INFO", "trickle-before-prack", reportSequence, trickleInfoFields, fragment))
	_, accepted := readInfoResponse(t, wireFixture, reportSequence, 200, first)
	requireTrickleInfoEmptyResponse(t, accepted)
	key := f.session.Info().Dialog
	requireTrickleEvent(t, sessionEvent(t, delivered), key, "a", iceOfferUfrag, iceOfferPwd, trickleLocalB)
	repeat, _, _ := f.readInitialProgress(t, 183, true)
	if !bytes.Equal(first, repeat) {
		t.Fatalf("INFO changed outstanding 183 retransmission\nfirst %q\nrepeat %q", first, repeat)
	}
	sessionNoEvent(t, f.media)
	f.send(t, f.prack(prackSequence, "trickle-exact-prack", reliableRAck(rseq, f.initial), ""))
	readPRACKFinal(t, f, prackSequence, 200, first)
	sessionEvent(t, prackSent)
	sessionUDPQuiet(t, f.peer, 260*time.Millisecond)
	sessionNoEvent(t, f.media)

	answer := trickleWireSDP(t, true, false, true)
	f.respond(t, 200, answer)
	_, final, _ := f.readInitialProgress(t, 200, false)
	requireTrickleRows(t, final, trickleICEOption)
	requireReinviteSDP(t, final, string(marshalDescription(t, answer)))
	sessionState(t, f.states, invite.Early, invite.Connecting)
	f.ackInitial(t)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	requireReinviteSuccessfulMedia(t, f.media)
	sessionNoEvent(t, delivered)
}

func TestTrickleInfoUnreliableAnswerReplaysUntilMatchingInDialogRequest(t *testing.T) {
	const t1 = 90 * time.Millisecond
	delivered := make(chan invite.TrickleEvent, 4)
	transportFailures := make(chan error, 4)
	defer func() {
		if t.Failed() {
			select {
			case err := <-transportFailures:
				t.Logf("INFO response transport failure: %v", err)
			default:
			}
		}
	}()
	offer := string(marshalDescription(t, trickleWireSDP(t, false, false, true)))
	f := startTrickleInfoServer(t, sipforge.TransactionTimers{T1: t1}, invite.SessionOptions{
		OnTrickle: func(_ *invite.Session, event invite.TrickleEvent) { delivered <- event },
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if info := tx.Info(); info.Role == sipforge.TransactionServer && string(info.Method.Token()) == "INFO" &&
				(event.Err != nil || event.Kind == sipforge.TransactionTransportFailure) {
				select {
				case transportFailures <- event.Err:
				default:
				}
			}
		},
	}, trickleInviteCaps, offer)
	answer := trickleWireSDP(t, true, false, true)
	f.respond(t, 183, answer)
	first, provisional, _ := f.readInitialProgress(t, 183, false)
	requireReinviteSDP(t, provisional, string(marshalDescription(t, answer)))
	requireTrickleRows(t, provisional, trickleICEOption)
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	for range 2 {
		replay, _, _ := f.readInitialProgress(t, 183, false)
		if !bytes.Equal(first, replay) {
			t.Fatalf("unreliable 183 replay changed bytes\nfirst %q\nrepeat %q", first, replay)
		}
	}
	const sequence = sessionRequestSequence + 1
	fixture := trickleServerDialog(f)
	fragment := trickleRawFragment(iceOfferUfrag, iceOfferPwd, "a", []string{trickleLocalA, trickleLocalB}, false)
	f.send(t, fixture.request("INFO", "stop-unreliable-183-replay", sequence, trickleInfoFields, fragment))
	_, accepted := readInfoResponse(t, fixture, sequence, 200, first)
	requireTrickleInfoEmptyResponse(t, accepted)
	requireTrickleEvent(t, sessionEvent(t, delivered), f.session.Info().Dialog, "a", iceOfferUfrag, iceOfferPwd, trickleLocalB)
	sessionUDPQuiet(t, f.peer, 5*t1)

	f.respond(t, 200, nil)
	_, final, _ := f.readInitialProgress(t, 200, false)
	if final.Body() == nil || !bytes.Equal(final.Body().Bytes(), provisional.Body().Bytes()) {
		t.Fatal("final 200 did not repeat the unreliable provisional answer unchanged")
	}
	sessionState(t, f.states, invite.Early, invite.Connecting)
	f.ackInitial(t)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	sessionNoEvent(t, delivered)
}

func TestTrickleInfoReliableDelayedOfferWaitsForFullAnswerInMatchingPRACK(t *testing.T) {
	const t1 = 230 * time.Millisecond
	const prackSeq = sessionRequestSequence + 1
	prackSent, reportCompleted := make(chan struct{}, 2), make(chan uint32, 2)
	f := startTrickleInfoServer(t, sipforge.TransactionTimers{T1: t1}, invite.SessionOptions{
		Reliability: invite.ReliabilitySupported,
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.StatusCode != 200 {
				return
			}
			info := tx.Info()
			switch {
			case info.Role == sipforge.TransactionServer && string(info.Method.Token()) == "PRACK" && info.CSeq == prackSeq &&
				event.Kind == sipforge.TransactionTransmit && !event.TransmittedAt.IsZero():
				prackSent <- struct{}{}
			case info.Role == sipforge.TransactionClient && string(info.Method.Token()) == "INFO" &&
				event.Kind == sipforge.TransactionReceive && event.Err == nil:
				reportCompleted <- info.CSeq
			}
		},
	}, "Require: 100rel\r\n"+trickleInviteCaps, "")
	offer := trickleWireSDP(t, false, false, true)
	answer := trickleWireSDP(t, true, false, true)
	f.respond(t, 183, offer)
	first, provisional, rseq := f.readInitialProgress(t, 183, true)
	requireReinviteSDP(t, provisional, string(marshalDescription(t, offer)))
	requireTrickleRows(t, provisional, trickleICEOption)
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	key := f.session.Info().Dialog
	if err := f.session.QueueTrickle(t.Context(), key, localTrickleAdditions(trickleLocalB)); err != nil {
		t.Fatal(err)
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	sessionNoEvent(t, f.media)

	f.send(t, f.prack(prackSeq, "answer-to-delayed-offer", reliableRAck(rseq, f.initial), string(marshalDescription(t, answer))))
	fixture := trickleServerDialog(f)
	var prackAccepted bool
	var report *sip.Message
	deadline := time.Now().Add(sessionTestWait)
	for !prackAccepted || report == nil {
		wire, request := sessionUDPReadUntil(t, f.peer, deadline)
		switch {
		case bytes.Equal(wire, first):
			continue
		case request.StatusCode() == 200 && sessionHeader(request, "CSeq") == fmt.Sprintf("%d PRACK", prackSeq):
			if prackAccepted {
				t.Fatalf("duplicate response to first PRACK: %q", wire)
			}
			sessionBody(t, request, "")
			prackAccepted = true
		case request.IsRequest() && string(request.Method().Token()) == "INFO" && report == nil:
			if sessionHeader(request, "Call-ID") != fixture.dialog || sessionHeader(request, "From") != fixture.local || sessionHeader(request, "To") != fixture.remote {
				t.Fatalf("report in a different dialog: %q", wire)
			}
			report = request
		default:
			t.Fatalf("unexpected traffic after PRACK containing full answer: %q", wire)
		}
	}
	requireOutgoingTrickleCandidates(t, report, trickleLocalA, trickleLocalB)
	f.send(t, reliableResponse(report, 200, "", "", "", ""))
	sessionEvent(t, prackSent)
	if got := sessionEvent(t, reportCompleted); got != infoCSeq(t, report) {
		t.Fatalf("INFO completion CSeq = %d, want %d", got, infoCSeq(t, report))
	}
	media := sessionEvent(t, f.media)
	if media.Err != nil || media.Remote == nil {
		t.Fatalf("matching PRACK did not establish media: %+v", media)
	}
	requireDescription(t, media.Remote, marshalDescription(t, answer))

	f.respond(t, 200, nil)
	_, final, _ := f.readInitialProgress(t, 200, false)
	requireTrickleRows(t, final, trickleICEOption)
	sessionBody(t, final, "")
	sessionState(t, f.states, invite.Early, invite.Connecting)
	f.ackInitial(t)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
}

func TestTrickleInfoOrdinaryPreviewThenReliableAnswerNeedsNoFinalSDPRepeat(t *testing.T) {
	f := startTrickleInfoClient(t, invite.SessionOptions{
		RecvInfo: []string{trickleICEOption}, Reliability: invite.ReliabilitySupported,
	}, false, true)
	answerWire := string(marshalDescription(t, f.answer))
	ordinary := reliableResponse(f.start, 183, tricklePeerTag, f.contact, trickleInviteCaps, answerWire)
	f.remote = sessionHeader(parseDescriptionMessage(t, ordinary), "To")
	f.send(t, ordinary)
	sessionState(t, f.states, invite.Calling, invite.Early)
	preview := sessionEvent(t, f.media)
	if preview.Err != nil || !preview.Preview {
		t.Fatalf("ordinary preview = %+v", preview)
	}
	requireDescription(t, preview.Remote, []byte(answerWire))
	_, proof := readInfoRequest(t, f.reinviteFixture)
	requireOutgoingTrickleCandidates(t, proof, trickleLocalA)
	f.send(t, reliableResponse(proof, 200, "", "", "", ""))

	const rseq = 401
	reliable := reliableResponse(f.start, 183, tricklePeerTag, f.contact, trickleInviteCaps+"Require: 100rel\r\nRSeq: 401\r\n", answerWire)
	f.send(t, reliable)
	_, prack := readReliablePRACK(t, f.peer, f.start, rseq, f.remote, f.contact)
	sessionBody(t, prack, "")
	f.send(t, reliableResponse(prack, 200, "", "", "", ""))
	f.send(t, reliableResponse(f.start, 200, tricklePeerTag, f.contact, trickleInviteCaps, ""))
	sessionState(t, f.states, invite.Early, invite.Connecting)
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, f.start, tricklePeerTag)
	sessionBody(t, ack, "")
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	f.checkMedia(t, string(marshalDescription(t, f.offer)), answerWire)
}

func TestTrickleInfoSerializesConfirmationsAcrossWillingEarlyForks(t *testing.T) {
	f := startTrickleInfoClient(t, invite.SessionOptions{RecvInfo: []string{trickleICEOption}}, false, false)
	const firstTag = "first-willing-fork"
	const secondTag = "second-willing-fork"
	firstProgress := reliableResponse(f.start, 183, firstTag, f.contact, trickleInviteCaps, "")
	f.remote = sessionHeader(parseDescriptionMessage(t, firstProgress), "To")
	f.send(t, firstProgress)
	sessionState(t, f.states, invite.Calling, invite.Early)
	_, first := readInfoRequest(t, f.reinviteFixture)
	requireOutgoingTrickleCandidates(t, first)

	secondProgress := reliableResponse(f.start, 183, secondTag, f.contact, trickleInviteCaps, "")
	f.remote = sessionHeader(parseDescriptionMessage(t, secondProgress), "To")
	f.send(t, secondProgress)
	sessionState(t, f.states, invite.Early, invite.Early)
	sessionUDPQuiet(t, f.peer, 22*time.Millisecond)
	f.send(t, reliableResponse(first, 200, "", "", "", ""))
	_, second := readInfoRequest(t, f.reinviteFixture)
	requireOutgoingTrickleCandidates(t, second)
	if sessionHeader(second, "Via") == sessionHeader(first, "Via") {
		t.Fatal("forks shared one INFO transaction branch")
	}
	f.send(t, reliableResponse(second, 200, "", "", "", ""))
	f.send(t, reliableResponse(f.start, 200, secondTag, f.contact, trickleInviteCaps, string(marshalDescription(t, f.answer))))
	sessionState(t, f.states, invite.Early, invite.Connecting)
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, f.start, secondTag)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	requireReinviteSuccessfulMedia(t, f.media)
}

func TestTrickleInfoReliableProvisionalAnswerAllowsOffererReportBeforePRACKFinal(t *testing.T) {
	prackSent := make(chan struct{}, 2)
	f := startTrickleInfoClient(t, invite.SessionOptions{
		RecvInfo: []string{trickleICEOption}, Reliability: invite.ReliabilitySupported,
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if info := tx.Info(); info.Role == sipforge.TransactionClient && string(info.Method.Token()) == "PRACK" &&
				event.Kind == sipforge.TransactionTransmit && event.Previous == sipforge.TransactionNull {
				prackSent <- struct{}{}
			}
		},
	}, false, true)
	const rseq = 401
	progress := reliableResponse(f.start, 183, tricklePeerTag, f.contact, trickleInviteCaps+"Require: 100rel\r\nRSeq: 401\r\n", string(marshalDescription(t, f.answer)))
	f.remote = sessionHeader(parseDescriptionMessage(t, progress), "To")
	f.send(t, progress)
	sessionState(t, f.states, invite.Calling, invite.Early)
	_, prack := readReliablePRACK(t, f.peer, f.start, rseq, f.remote, f.contact)
	sessionEvent(t, prackSent)
	key := f.session.Info().Dialog
	if err := f.session.QueueTrickle(t.Context(), key, localTrickleAdditions(trickleLocalB)); err != nil {
		t.Fatal(err)
	}
	_, report := readInfoRequest(t, f.reinviteFixture)
	requireOutgoingTrickleCandidates(t, report, trickleLocalA, trickleLocalB)
	f.send(t, reliableResponse(report, 200, "", "", "", ""))
	f.send(t, reliableResponse(prack, 200, "", "", "", ""))
	f.send(t, reliableResponse(f.start, 200, tricklePeerTag, f.contact, trickleInviteCaps, ""))
	sessionState(t, f.states, invite.Early, invite.Connecting)
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, f.start, tricklePeerTag)
	sessionBody(t, ack, "")
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	f.checkMedia(t, string(marshalDescription(t, f.offer)), string(marshalDescription(t, f.answer)))
}
