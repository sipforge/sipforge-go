package invite_test

import (
	"bytes"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func (f *reinviteFixture) answer(t *testing.T, status int, reason string, description *sdp.SessionDescription) {
	t.Helper()
	out, err := f.session.PrepareReinviteResponse(status, reason, description)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendReinviteResponse(t.Context(), out); err != nil {
		out.Release()
		t.Fatal(err)
	}
}

func TestReinviteIncomingOfferedAutoWaitsForAnswerAndReplaysUntilExactACK(t *testing.T) {
	notifications := make(chan any, 8)
	const modificationCSeq = sessionRequestSequence + 3
	const t1 = 90 * time.Millisecond
	f := establishReinvite(t, sipforge.TransactionTimers{T1: t1, T2: 2 * t1}, sipforge.TransactionClient, invite.SessionOptions{
		OnOfferDetail: func(_ *invite.Session, event invite.OfferEvent) { notifications <- event },
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			notifications <- event
			return invite.ReinviteAutomatic
		},
	})
	key := f.session.Info().Dialog
	mixed := mixedFixture("offered-reinvite-entity",
		mimeFixture{headers: "Content-Type: text/plain\r\nContent-Disposition: render;handling=optional\r\n", content: []byte("Unrelated body")},
		mimeFixture{headers: sdpField, content: []byte(reinviteChangedAnswer)},
	)
	f.send(t, f.request("INVITE", "incoming-auto", modificationCSeq, "Content-Type: multipart/mixed;boundary=offered-reinvite-entity\r\n", mixed))
	notification := sessionEvent(t, notifications)
	offer, ok := notification.(invite.OfferEvent)
	if !ok || offer.CSeq != modificationCSeq || offer.Dialog != key {
		t.Fatalf("first notification = %+v, want the matching offer", notification)
	}
	requireDescription(t, offer.Description, []byte(reinviteChangedAnswer))
	notification = sessionEvent(t, notifications)
	control, ok := notification.(invite.ReinviteEvent)
	if !ok || control.CSeq != modificationCSeq || control.Request == nil || control.Request.Method().Kind() != sip.MethodInvite {
		t.Fatalf("second notification = %+v, want response control on owned INVITE", notification)
	}
	requireDescription(t, control.Offer, []byte(reinviteChangedAnswer))
	// The callback delegated handling without providing an answer.
	f.quietExceptTrying(t, 25*time.Millisecond)
	f.checkMedia(t, fullDescription, sessionAnswer)
	if err := f.session.SetAnswer(pionDescription(t, []byte(reinviteChangedOffer))); err != nil {
		t.Fatal(err)
	}
	firstWire, success := f.response(t, modificationCSeq, 200)
	requireReinviteSDP(t, success, reinviteChangedOffer)
	if sessionHeader(success, "Call-ID") != f.dialog || sessionHeader(success, "From") != f.remote || sessionHeader(success, "To") != f.local {
		t.Fatal("success used different dialog parties")
	}
	f.send(t, f.request("ACK", "wrong-ack", modificationCSeq+1, "", nil))
	replay, _ := f.response(t, modificationCSeq, 200)
	if !bytes.Equal(firstWire, replay) {
		t.Fatalf("re-INVITE replay bytes = %q, want %q", replay, firstWire)
	}
	f.send(t, f.request("ACK", "right-ack", modificationCSeq, "", nil))
	requireReinviteSuccessfulMedia(t, f.media)
	sessionUDPQuiet(t, f.peer, 2*t1+25*time.Millisecond)
	f.checkMedia(t, reinviteChangedOffer, reinviteChangedAnswer)
	f.checkSession(t, key)
}

func TestReinviteIncomingOfferlessOffersActiveAfterRejectedChange(t *testing.T) {
	offers := make(chan invite.OfferEvent, 8)
	requests := make(chan invite.ReinviteEvent, 8)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnOfferDetail: func(_ *invite.Session, event invite.OfferEvent) { offers <- event },
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			requests <- event
			return invite.ReinviteManual
		},
	})
	requireDescription(t, sessionEvent(t, offers).Description, []byte(fullDescription))
	key := f.session.Info().Dialog
	first := sessionRequestSequence + 1
	f.send(t, f.request("INVITE", "incoming-reject", first, sdpField, []byte(reinviteChangedOffer)))
	requireDescription(t, sessionEvent(t, offers).Description, []byte(reinviteChangedOffer))
	if got := sessionEvent(t, requests); got.CSeq != uint32(first) || got.Offer == nil {
		t.Fatalf("offered response control = %+v", got)
	}
	f.answer(t, 183, "Session Progress", pionDescription(t, []byte(reinviteChangedAnswer)))
	_, provisional := f.response(t, first, 183)
	requireReinviteSDP(t, provisional, reinviteChangedAnswer)
	preview := sessionEvent(t, f.media)
	if preview.Err != nil || !preview.Preview {
		t.Fatalf("incoming preview = %+v", preview)
	}
	f.checkMedia(t, sessionAnswer, fullDescription)
	f.checkSession(t, key)
	f.answer(t, 488, "Not Acceptable Here", nil)
	f.response(t, first, 488)
	f.send(t, f.request("ACK", "incoming-reject", first, "", nil))
	f.checkMedia(t, sessionAnswer, fullDescription)

	second := first + 1
	f.send(t, f.request("INVITE", "incoming-delay", second, "", nil))
	if got := sessionEvent(t, requests); got.CSeq != uint32(second) || got.Offer != nil {
		t.Fatalf("offerless response control = %+v", got)
	}
	sessionNoEvent(t, offers)
	f.answer(t, 200, "OK", nil)
	_, success := f.response(t, second, 200)
	requireReinviteSDP(t, success, sessionAnswer)
	f.send(t, f.request("ACK", "incoming-delay-ack", second, sdpField, []byte(reinviteChangedOffer)))
	// An ordinary rejected exchange can report an error before this success.
	for {
		result := sessionEvent(t, f.media)
		if result.Err == nil && !result.Preview && result.Local != nil && result.Remote != nil {
			break
		}
	}
	f.checkMedia(t, sessionAnswer, reinviteChangedOffer)
	f.checkSession(t, key)
}

func TestReinviteOverlapMatchesDirectionAndRetainsFirstExchange(t *testing.T) {
	controls := make(chan invite.ReinviteEvent, 8)
	completed := make(chan int, 2)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 180 * time.Millisecond}, sipforge.TransactionClient, invite.SessionOptions{
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, e sipforge.TransactionEvent) {
			if tx.Info().Role == sipforge.TransactionServer && e.Kind == sipforge.TransactionTransmit &&
				(e.StatusCode == 491 || e.StatusCode == 500) {
				completed <- e.StatusCode
			}
		},
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			controls <- event
			return invite.ReinviteManual
		},
	})
	key := f.session.Info().Dialog
	outgoing := f.outgoing(t, pionDescription(t, []byte(reinviteChangedOffer)), invite.ReinviteOptions{})
	checkRejectedPreparation := func() {
		t.Helper()
		for _, offer := range []*sdp.SessionDescription{nil, pionDescription(t, []byte(reinviteChangedOffer))} {
			draft, err := f.session.PrepareReinvite(offer)
			if draft != nil {
				draft.Release()
			}
			if !errors.Is(err, sipforge.ErrDialogState) || draft != nil {
				t.Fatalf("overlapping INVITE preparation = %v, %v", draft, err)
			}
		}
	}
	checkRejectedPreparation()
	f.send(t, f.request("INVITE", "crossed-reinvite", 5, sdpField, []byte(reinviteChangedAnswer)))
	f.response(t, 5, 491)
	if status := sessionEvent(t, completed); status != 491 {
		t.Fatalf("completed glare transmit = %d, want 491", status)
	}
	f.send(t, f.request("ACK", "crossed-reinvite", 5, "", nil))
	sessionNoEvent(t, controls)
	f.send(t, sessionResponse(outgoing, 488, "Not Acceptable Here", "", "", ""))
	sessionUDPRequest(t, f.peer, sip.MethodAck)
	if event := sessionEvent(t, f.media); event.Err == nil {
		t.Fatalf("outgoing failure reported successful media: %+v", event)
	}

	f.send(t, f.request("INVITE", "earlier-reinvite", 6, "", nil))
	if first := sessionEvent(t, controls); first.CSeq != 6 || first.Offer != nil {
		t.Fatalf("unexpected first pending INVITE = %+v", first)
	}
	checkRejectedPreparation()
	f.send(t, f.request("INVITE", "newer-reinvite", 7, sdpField, []byte(reinviteChangedAnswer)))
	_, reply := f.response(t, 7, 500)
	if status := sessionEvent(t, completed); status != 500 {
		t.Fatalf("completed overlap transmit = %d, want 500", status)
	}
	retry := sessionHeader(reply, "Retry-After")
	seconds, err := strconv.Atoi(retry)
	if err != nil || seconds < 0 || seconds > 10 {
		t.Fatalf("Retry-After = %q, want integer in [0,10]", retry)
	}
	f.send(t, f.request("ACK", "newer-reinvite", 7, "", nil))
	sessionNoEvent(t, controls)
	f.answer(t, 200, "OK", nil)
	_, success := f.response(t, 6, 200)
	requireReinviteSDP(t, success, fullDescription)
	f.send(t, f.request("ACK", "earlier-reinvite-ack", 6, sdpField, []byte(reinviteChangedAnswer)))
	requireReinviteSuccessfulMedia(t, f.media)
	f.checkMedia(t, fullDescription, reinviteChangedAnswer)
	f.checkSession(t, key)
}

func TestReinviteIncomingCancelExecutionBoundary(t *testing.T) {
	for _, outcome := range []struct {
		name      string
		executed  bool
		finalSent bool
		code      int
	}{
		{"before execution", false, false, 487},
		{"after execution", true, false, 200},
		{"after success", false, true, 200},
	} {
		t.Run(outcome.name, func(t *testing.T) {
			controls := make(chan invite.ReinviteEvent, 4)
			f := establishReinvite(t, sipforge.TransactionTimers{T1: 180 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
				OnReinvite: func(_ *invite.Session, e invite.ReinviteEvent) invite.ReinviteMode {
					controls <- e
					return invite.ReinviteManual
				},
			})
			key := f.session.Info().Dialog
			sequence := sessionRequestSequence + 1
			f.send(t, f.request("INVITE", "cancel-modification", sequence, sdpField, []byte(reinviteChangedOffer)))
			if event := sessionEvent(t, controls); event.CSeq != uint32(sequence) {
				t.Fatalf("incoming modification CSeq = %d, want %d", event.CSeq, sequence)
			}
			f.answer(t, 180, "Ringing", nil)
			f.response(t, sequence, 180)
			if err := f.session.SetAnswer(pionDescription(t, []byte(reinviteChangedAnswer))); err != nil {
				t.Fatal(err)
			}
			if outcome.executed {
				if err := f.session.MarkReinviteExecuted(); err != nil {
					t.Fatal(err)
				}
			}
			var final *sip.Message
			if outcome.finalSent {
				f.answer(t, 200, "OK", nil)
				_, final = f.response(t, sequence, 200)
			}
			f.send(t, f.request("CANCEL", "cancel-modification", sequence, "", nil))
			cancelReceived := false
			deadline := time.Now().Add(sessionTestWait)
			for !cancelReceived || final == nil {
				_, response := sessionUDPReadUntil(t, f.peer, deadline)
				switch sessionCSeqMethod(t, response) {
				case "CANCEL":
					if response.StatusCode() != 200 {
						t.Fatalf("CANCEL = %d, want 200", response.StatusCode())
					}
					cancelReceived = true
				case "INVITE":
					if response.StatusCode() != outcome.code {
						t.Fatalf("INVITE final = %d, want %d", response.StatusCode(), outcome.code)
					}
					final = response
				default:
					t.Fatalf("unexpected response to %q while canceling INVITE", sessionHeader(response, "CSeq"))
				}
			}
			ackBranch := "cancel-modification"
			if outcome.code == 200 {
				ackBranch = "cancel-success-ack"
				requireReinviteSDP(t, final, reinviteChangedAnswer)
			}
			f.send(t, f.request("ACK", ackBranch, sequence, "", nil))
			if outcome.code == 200 {
				requireReinviteSuccessfulMedia(t, f.media)
				f.checkMedia(t, reinviteChangedAnswer, reinviteChangedOffer)
			} else {
				f.checkMedia(t, sessionAnswer, fullDescription)
			}
			sessionUDPQuiet(t, f.peer, 50*time.Millisecond)
			f.checkSession(t, key)
		})
	}
}

func TestReinviteMissingSuccessACKEndsSession(t *testing.T) {
	controls := make(chan invite.ReinviteEvent, 4)
	const t1 = 18 * time.Millisecond
	f := establishReinvite(t, sipforge.TransactionTimers{T1: t1, T2: 110 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnReinvite: func(_ *invite.Session, e invite.ReinviteEvent) invite.ReinviteMode {
			controls <- e
			return invite.ReinviteManual
		},
	})
	const sequence = sessionRequestSequence + 1
	f.send(t, f.request("INVITE", "reinvite-never-acked", sequence, sdpField, []byte(reinviteChangedOffer)))
	sessionEvent(t, controls)
	before := time.Now()
	f.answer(t, 200, "OK", pionDescription(t, []byte(reinviteChangedAnswer)))
	first, _ := f.response(t, sequence, 200)
	var bye *sip.Message
	repeats := 0
	deadline := before.Add(3 * time.Second)
	for bye == nil {
		wire, next := sessionUDPReadUntil(t, f.peer, deadline)
		if next.Method().Kind() == sip.MethodBye {
			bye = next
			break
		}
		if !bytes.Equal(wire, first) {
			t.Fatalf("unacknowledged final replay = %q, want %q", wire, first)
		}
		repeats++
	}
	if elapsed := time.Since(before); elapsed < 64*t1 || repeats < 2 {
		t.Fatalf("BYE sent after %v and %d repeats, want at least %v and repeated success", elapsed, repeats, 64*t1)
	}
	if sessionHeader(bye, "Call-ID") != f.dialog || sessionHeader(bye, "From") != f.local || sessionHeader(bye, "To") != f.remote {
		t.Fatal("missing ACK BYE was sent on a different dialog")
	}
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
	end := sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
	if end.Cause.Code != 408 || end.Cause.Received {
		t.Fatalf("missing ACK cause = %+v, want local 408", end.Cause)
	}
	sessionUDPQuiet(t, f.peer, 120*time.Millisecond)
}

func TestReinviteNewerTargetRefreshSupersedesMissingACK(t *testing.T) {
	controls := make(chan invite.ReinviteEvent, 4)
	offers := make(chan invite.OfferEvent, 4)
	localControl := make(chan invite.ReinviteEvent, 4)
	fresh := pionDescription(t, []byte(reinviteChangedAnswer))
	const t1 = 18 * time.Millisecond
	f := establishReinvite(t, sipforge.TransactionTimers{T1: t1, T2: 90 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnOfferDetail: func(_ *invite.Session, e invite.OfferEvent) { offers <- e },
		OnReinvite: func(_ *invite.Session, e invite.ReinviteEvent) invite.ReinviteMode {
			controls <- e
			return invite.ReinviteManual
		},
		LocalReinviteOffer: func(_ *invite.Session, e invite.ReinviteEvent) (*sdp.SessionDescription, error) {
			localControl <- e
			return fresh, nil
		},
	})
	requireDescription(t, sessionEvent(t, offers).Description, []byte(fullDescription))
	const earlier = sessionRequestSequence + 1
	const newer = earlier + 1
	updatedContact := "Contact: <sip:updated@" + sessionPeerAddress(f.peer).String() + ">\r\n"
	f.send(t, f.request("INVITE", "refresh-lost-ack", earlier, updatedContact+sdpField, []byte(reinviteChangedOffer)))
	sessionEvent(t, offers)
	sessionEvent(t, controls)
	f.answer(t, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
	oldSuccess, _ := f.response(t, earlier, 200)
	oldFinalAt := time.Now()
	requireReinviteSuccessfulMedia(t, f.media)

	f.send(t, f.request("INVITE", "refresh-successor", newer, updatedContact, nil))
	if event := sessionEvent(t, localControl); event.CSeq != newer || event.Request == nil || event.Offer != nil {
		t.Fatalf("local offer request = %+v, want owned offerless %d", event, newer)
	}
	sessionNoEvent(t, offers)
	if event := sessionEvent(t, controls); event.CSeq != newer || event.Offer != nil {
		t.Fatalf("response control for newer request = %+v", event)
	}
	f.answer(t, 200, "OK", nil)
	newSequence := strconv.Itoa(newer) + " INVITE"
	deadline := oldFinalAt.Add(64*t1 + 200*time.Millisecond)
	for {
		wire, reply := sessionUDPReadUntil(t, f.peer, deadline)
		if bytes.Equal(wire, oldSuccess) || reply.StatusCode() == 100 {
			continue
		}
		if reply.StatusCode() != 200 || sessionHeader(reply, "CSeq") != newSequence {
			t.Fatalf("newer re-INVITE final = %q, want 200 for %s", wire, newSequence)
		}
		requireReinviteSDP(t, reply, reinviteChangedAnswer)
		break
	}

	f.send(t, f.request("ACK", "refresh-successor-ack", newer, sdpField, []byte(reinviteChangedOffer)))
	key := f.session.Info().Dialog
	requireReinviteSuccessfulMedia(t, f.media)
	draft, err := f.session.PrepareReinvite(nil)
	if err != nil {
		t.Fatalf("older superseded success still blocked local INVITE before replay expiry: %v", err)
	}
	draft.Release()
	if err := f.peer.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var datagram [8192]byte
	for {
		n, _, err := f.peer.ReadFromUDPAddrPort(datagram[:])
		if err != nil {
			var networkError net.Error
			if !errors.As(err, &networkError) || !networkError.Timeout() {
				t.Fatal(err)
			}
			break
		}
		if !bytes.Equal(datagram[:n], oldSuccess) {
			t.Fatalf("older ACK deadline or duplicate triggered unexpected traffic: %q", datagram[:n])
		}
	}
	// The older success exceeded its original timer with no ACK. A now
	// stale ACK cannot change the newer offer and answer.
	f.send(t, f.request("ACK", "refresh-old-ack", earlier, "", nil))
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	f.checkMedia(t, reinviteChangedAnswer, reinviteChangedOffer)
	f.checkSession(t, key)
}
