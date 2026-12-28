package invite_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func requireReinvitePreparationBlocked(t *testing.T, session *invite.Session) {
	t.Helper()
	draft, err := session.PrepareReinvite(nil)
	if draft != nil {
		draft.Release()
	}
	if draft != nil || !errors.Is(err, sipforge.ErrDialogState) {
		t.Fatalf("local INVITE preparation while an inbound exchange is pending = %v, %v", draft, err)
	}
}

func isReinviteAcceptedACK(tx *sipforge.Transaction, event sipforge.TransactionEvent, sequence uint32) bool {
	info := tx.Info()
	return info.Role == sipforge.TransactionServer && info.Method.Kind() == sip.MethodInvite && info.CSeq == sequence &&
		event.Kind == sipforge.TransactionReceive && event.State == sipforge.TransactionAccepted && event.Receive != nil &&
		event.Receive.Message().Method().Kind() == sip.MethodAck
}

func TestReinviteFailedInboundACKBlocksOnlyOutgoing(t *testing.T) {
	const rejected = sessionRequestSequence + 1
	const admitted = rejected + 1
	controls := make(chan invite.ReinviteEvent, 4)
	failedSent, failedACK, acceptedACK := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 180 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			controls <- event
			return invite.ReinviteManual
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if isReinviteAcceptedACK(tx, event, admitted) {
				acceptedACK <- struct{}{}
			}
			if tx.Info().CSeq != rejected || tx.Info().Method.Kind() != sip.MethodInvite {
				return
			}
			if event.Kind == sipforge.TransactionTransmit && event.StatusCode == 488 {
				failedSent <- struct{}{}
			}
			if event.State == sipforge.TransactionConfirmed {
				failedACK <- struct{}{}
			}
		},
	})
	key := f.session.Info().Dialog
	draft, err := f.session.PrepareReinvite(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer draft.Release()

	contact := "Contact: <sip:caller@" + sessionPeerAddress(f.peer).String() + ">\r\n"
	f.send(t, f.request("INVITE", "failed-needs-ack", rejected, contact+sdpField, []byte(reinviteChangedOffer)))
	if event := sessionEvent(t, controls); event.CSeq != rejected {
		t.Fatalf("first response control CSeq = %d, want %d", event.CSeq, rejected)
	}
	f.answer(t, 488, "Not Acceptable Here", nil)
	f.response(t, rejected, 488)
	sessionEvent(t, failedSent)
	requireReinvitePreparationBlocked(t, f.session)
	if err := f.session.SendReinvite(t.Context(), draft, invite.ReinviteOptions{}); !errors.Is(err, sipforge.ErrDialogState) || draft.Message() == nil {
		t.Fatalf("preexisting INVITE draft admission = %v, retained = %t", err, draft.Message() != nil)
	}

	f.send(t, f.request("INVITE", "next-remote-exchange", admitted, contact+sdpField, []byte(reinviteChangedOffer)))
	if event := sessionEvent(t, controls); event.CSeq != admitted {
		t.Fatalf("higher incoming INVITE response control CSeq = %d, want %d", event.CSeq, admitted)
	}
	f.answer(t, 200, "OK", pionDescription(t, []byte(reinviteChangedAnswer)))
	f.response(t, admitted, 200)
	f.send(t, f.request("ACK", "next-remote-ack", admitted, "", nil))
	sessionEvent(t, acceptedACK)
	requireReinviteSuccessfulMedia(t, f.media)
	// The successful newer exchange cannot release the first failure's ACK hold.
	requireReinvitePreparationBlocked(t, f.session)

	f.send(t, f.request("ACK", "failed-needs-ack", rejected, "", nil))
	sessionEvent(t, failedACK)
	next, err := f.session.PrepareReinvite(nil)
	if err != nil {
		t.Fatalf("preparation after the matching failure ACK: %v", err)
	}
	next.Release()
	f.checkSession(t, key)
}

func TestReinviteCrossingInitialSuccessGets491UntilExactACK(t *testing.T) {
	const t1 = 120 * time.Millisecond
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: t1, T2: 2 * t1})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	controls := make(chan invite.ReinviteEvent, 4)
	glareSent := make(chan struct{}, 1)
	options := invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			controls <- event
			return invite.ReinviteManual
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if tx.Info().CSeq == sessionRequestSequence+1 && event.Kind == sipforge.TransactionTransmit && event.StatusCode == 491 {
				glareSent <- struct{}{}
			}
		},
	}
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", options)
	host, initial, target, _ := sessionInitialServerInvite(t, transport, peer, results)
	sessionSendResponse(t, host, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
	first, response := sessionUDPRead(t, peer)
	if response.StatusCode() != 200 {
		t.Fatalf("initial final = %d, want 200", response.StatusCode())
	}
	sessionState(t, states, invite.Null, invite.Connecting)
	f := &reinviteFixture{
		endpoint: endpoint, transport: transport, peer: peer, session: host, states: states,
		start: initial, local: sessionHeader(response, "To"), remote: sessionHeader(response, "From"),
		target: target, dialog: sessionHeader(initial, "Call-ID"),
	}
	overlap := sessionRequestSequence + 1
	f.send(t, f.request("INVITE", "crossed-initial-ack", overlap, sdpField, []byte(reinviteChangedOffer)))
	f.response(t, overlap, 491)
	sessionEvent(t, glareSent)
	f.send(t, f.request("ACK", "crossed-initial-ack", overlap, "", nil))
	sessionNoEvent(t, controls)
	// ACK for the refused transaction cannot acknowledge the first 2xx.
	replay, _ := f.response(t, sessionRequestSequence, 200)
	if !bytes.Equal(first, replay) || host.Info().State != invite.Connecting {
		t.Fatal("glare changed initial success replay or confirmed the session prematurely")
	}

	f.send(t, f.request("ACK", "matching-initial-ack", sessionRequestSequence, "", nil))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	next := overlap + 1
	f.send(t, f.request("INVITE", "after-initial-ack", next, sdpField, []byte(reinviteChangedOffer)))
	if e := sessionEvent(t, controls); e.CSeq != uint32(next) {
		t.Fatalf("post-ACK response control CSeq = %d, want %d", e.CSeq, next)
	}
}

func TestReinvitePendingACKAnswerRefusesCrossingINVITE(t *testing.T) {
	const earlier = sessionRequestSequence + 1
	const crossed = earlier + 1
	controls := make(chan invite.ReinviteEvent, 4)
	glareSent := make(chan struct{}, 1)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 180 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			controls <- event
			return invite.ReinviteManual
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if tx.Info().CSeq == crossed && event.Kind == sipforge.TransactionTransmit && event.StatusCode == 491 {
				glareSent <- struct{}{}
			}
		},
	})
	key := f.session.Info().Dialog
	// The earlier offerless request keeps the original Contact, so a newer
	// sequence alone does not qualify as recovery after a target refresh.
	contact := "Contact: <sip:caller@" + sessionPeerAddress(f.peer).String() + ">\r\n"
	f.send(t, f.request("INVITE", "await-ack-answer", earlier, contact, nil))
	if e := sessionEvent(t, controls); e.CSeq != earlier || e.Offer != nil {
		t.Fatalf("original offerless response control = %+v", e)
	}
	f.answer(t, 200, "OK", nil)
	_, success := f.response(t, earlier, 200)
	requireReinviteSDP(t, success, sessionAnswer)
	requireReinvitePreparationBlocked(t, f.session)
	f.send(t, f.request("INVITE", "crossed-ack-answer", crossed, contact+sdpField, []byte(reinviteChangedOffer)))
	f.response(t, crossed, 491)
	sessionEvent(t, glareSent)
	f.send(t, f.request("ACK", "crossed-ack-answer", crossed, "", nil))
	f.checkMedia(t, sessionAnswer, fullDescription)
	sessionNoEvent(t, controls)

	f.send(t, f.request("ACK", "matching-ack-answer", earlier, sdpField, []byte(reinviteChangedOffer)))
	requireReinviteSuccessfulMedia(t, f.media)
	f.checkMedia(t, sessionAnswer, reinviteChangedOffer)
	f.checkSession(t, key)

	const next = crossed + 1
	f.send(t, f.request("INVITE", "after-ack-answer", next, contact+sdpField, []byte(reinviteChangedOffer)))
	if e := sessionEvent(t, controls); e.CSeq != next {
		t.Fatalf("post-ACK response control CSeq = %d, want %d", e.CSeq, next)
	}
}

func TestReinviteOfferedSuccessACKBlocksOnlyOutgoing(t *testing.T) {
	const earlier = sessionRequestSequence + 1
	const newer = earlier + 1
	controls := make(chan invite.ReinviteEvent, 4)
	acks := make(chan uint32, 4)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 140 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			controls <- event
			return invite.ReinviteManual
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			for _, seq := range [...]uint32{earlier, newer} {
				if isReinviteAcceptedACK(tx, event, seq) {
					acks <- seq
				}
			}
		},
	})
	key := f.session.Info().Dialog
	draft, err := f.session.PrepareReinvite(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer draft.Release()

	// Keep the initial Contact to exercise the ordinary ACK hold.
	contact := "Contact: <sip:caller@" + sessionPeerAddress(f.peer).String() + ">\r\n"
	f.send(t, f.request("INVITE", "success-awaits-ack", earlier, contact+sdpField, []byte(reinviteChangedOffer)))
	if event := sessionEvent(t, controls); event.CSeq != earlier {
		t.Fatalf("response control CSeq = %d, want %d", event.CSeq, earlier)
	}
	f.answer(t, 200, "OK", pionDescription(t, []byte(reinviteChangedAnswer)))
	first, _ := f.response(t, earlier, 200)
	requireReinviteSuccessfulMedia(t, f.media)
	requireReinvitePreparationBlocked(t, f.session)
	if err := f.session.SendReinvite(t.Context(), draft, invite.ReinviteOptions{}); !errors.Is(err, sipforge.ErrDialogState) || draft.Message() == nil {
		t.Fatalf("existing draft after offered 2xx = %v, retained = %t", err, draft.Message() != nil)
	}

	f.send(t, f.request("ACK", "incorrect-ack-seq", newer, "", nil))
	wrongDialog := f.request("ACK", "incorrect-ack-dialog", earlier, "", nil)
	f.send(t, bytes.Replace(wrongDialog, []byte("To: "+f.local), []byte("To: <sip:callee@example.test>;tag=unrelated"), 1))
	replayed, _ := f.response(t, earlier, 200)
	if !bytes.Equal(first, replayed) {
		t.Fatal("unmatched ACK changed successful response replay")
	}
	sessionNoEvent(t, acks)
	requireReinvitePreparationBlocked(t, f.session)

	f.send(t, f.request("INVITE", "newer-than-accepted-success", newer, contact+sdpField, []byte(reinviteChangedOffer)))
	if event := sessionEvent(t, controls); event.CSeq != newer {
		t.Fatalf("newer incoming re-INVITE response control CSeq = %d, want %d", event.CSeq, newer)
	}
	answer, err := f.session.PrepareReinviteResponse(200, "OK", pionDescription(t, []byte(reinviteChangedAnswer)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if answer.Message() != nil {
			answer.Release()
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), sessionTestWait)
	defer cancel()
	retry := time.NewTicker(time.Millisecond)
	defer retry.Stop()
	for {
		err := f.session.SendReinviteResponse(ctx, answer)
		if err == nil {
			break
		}
		// The older response can still own the UDP write slot while its
		// retransmission is visible at the peer. Resubmit the retained draft.
		if !errors.Is(err, sipforge.ErrEndpointCapacity) || answer.Message() == nil {
			t.Fatal(err)
		}
		select {
		case <-retry.C:
		case <-ctx.Done():
			t.Fatalf("UDP write slot did not become available: %v", err)
		}
	}
	f.response(t, newer, 200)
	requireReinviteSuccessfulMedia(t, f.media)
	requireReinvitePreparationBlocked(t, f.session)
	f.send(t, f.request("ACK", "correct-newer-ack", newer, "", nil))
	if seq := sessionEvent(t, acks); seq != newer {
		t.Fatalf("newer matched ACK CSeq = %d, want %d", seq, newer)
	}
	requireReinvitePreparationBlocked(t, f.session)
	f.send(t, f.request("ACK", "correct-earlier-ack", earlier, "", nil))
	if seq := sessionEvent(t, acks); seq != earlier {
		t.Fatalf("older matched ACK CSeq = %d, want %d", seq, earlier)
	}
	next, err := f.session.PrepareReinvite(nil)
	if err != nil {
		t.Fatalf("preparation after both success ACKs: %v", err)
	}
	next.Release()
	f.checkSession(t, key)
}
