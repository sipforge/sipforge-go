package invite_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestUpdatePendingIncomingRequestSettlesOnBye(t *testing.T) {
	for _, test := range []struct {
		local, busy bool
	}{{}, {local: true}, {local: true, busy: true}} {
		t.Run(fmt.Sprintf("local=%t/busy=%t", test.local, test.busy), func(t *testing.T) {
			f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond},
				sipforge.TransactionClient, fullDescription, "")
			f.confirm(t, updateAllow)
			const sequence = 605
			f.send(t, f.request(updateMethod, sequence, "update-before-bye", f.peerContact, "", reinviteChangedAnswer))
			f.requireOffer(t, reinviteChangedAnswer)
			f.requireControl(t, sequence, reinviteChangedAnswer)
			var saturated atomic.Bool
			if test.busy {
				dialog := f.session.Dialog()
				defer dialog.Release()
				if _, err := dialog.Endpoint().RegisterModule(sipforge.Module{
					Name: "update-test-terminal-write-capacity",
					TransmitResponse: func(out *sipforge.SendContext) error {
						message := out.Message()
						if message.StatusCode() == 487 && sessionHeader(message, "CSeq") == "605 UPDATE" &&
							saturated.CompareAndSwap(false, true) {
							return sipforge.ErrEndpointCapacity
						}
						return nil
					},
				}); err != nil {
					t.Fatal(err)
				}
			}
			if test.local {
				end, err := f.session.PrepareEnd(invite.Cause{})
				if err != nil {
					t.Fatal(err)
				}
				defer end.Release()
				if err := end.Send(t.Context()); err != nil {
					t.Fatal(err)
				}
			} else {
				f.send(t, f.request("BYE", sequence+1, "bye-during-update", "", "", ""))
			}
			var receivedBye, receivedUpdate bool
			for !receivedBye || !receivedUpdate {
				wire, message := sessionUDPRead(t, f.peer)
				switch {
				case test.local && message.Method().Kind() == sip.MethodBye:
					receivedBye = true
					f.send(t, sessionResponse(message, 200, "OK", "", "", ""))
				case !test.local && message.StatusCode() == 200 && sessionHeader(message, "CSeq") == "606 BYE":
					receivedBye = true
				case message.StatusCode() == 487 && sessionHeader(message, "CSeq") == "605 UPDATE":
					sessionBody(t, message, "")
					receivedUpdate = true
				default:
					t.Fatalf("unexpected SIP after BYE: %q", wire)
				}
			}
			sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
			checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)
			f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 487, sequence)
			sessionNoEvent(t, f.media)
			if test.busy && !saturated.Load() {
				t.Fatal("terminal UPDATE response did not exercise the injected capacity failure")
			}
		})
	}
}

func TestUpdateRejectsChangedDescriptionWithUnchangedOriginVersion(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond},
		sipforge.TransactionClient, fullDescription, "")
	f.confirm(t, updateAllow)
	const sequence = 605
	changed := strings.Replace(sessionAnswer, "m=audio 44500", "m=audio 44509", 1)
	f.send(t, f.request(updateMethod, sequence, "update-same-version", f.peerContact, "", changed))
	_, reply := f.readReply(t, 488, "605 UPDATE")
	if sessionHeader(reply, "Warning") == "" {
		t.Fatal("invalid UPDATE offer version did not produce Warning")
	}
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 488, sequence)
	checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)
	sessionNoEvent(t, f.notifications)
	sessionNoEvent(t, f.media)

	f.send(t, f.request(updateMethod, sequence+1, "update-unchanged-offer", f.peerContact, "", sessionAnswer))
	f.requireOffer(t, sessionAnswer)
	f.requireControl(t, sequence+1, sessionAnswer)
	f.answerUpdate(t, 200, pionDescription(t, []byte(fullDescription)))
	_, accepted := f.readReply(t, 200, "606 UPDATE")
	requireReinviteSDP(t, accepted, fullDescription)
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 200, sequence+1)
	f.requireMedia(t)

	f.send(t, f.request(updateMethod, sequence+2, "update-advanced-version", f.peerContact, "", reinviteChangedAnswer))
	f.requireOffer(t, reinviteChangedAnswer)
	f.requireControl(t, sequence+2, reinviteChangedAnswer)
}

func TestUpdateAutomaticReplyVetoAfterDeadlineStillSends504(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 50 * time.Millisecond, T2: 90 * time.Millisecond, TD: 180 * time.Millisecond})
	if err := service.EnableUpdate(); err != nil {
		t.Fatal(err)
	}
	transport, peer := sessionUDP(t, endpoint)
	f := &updateTestPeer{
		transport: transport, peer: peer, role: sipforge.TransactionServer,
		localContact: "sip:callee@" + transport.LocalAddr().String(),
		peerContact:  "sip:caller@" + sessionPeerAddress(peer).String(),
		states:       make(chan invite.StateEvent, 8),
	}
	controls := make(chan invite.UpdateEvent, 2)
	decided := make(chan struct{})
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { f.states <- event },
		OnUpdate: func(_ *invite.Session, event invite.UpdateEvent) invite.UpdateMode {
			controls <- event
			return invite.UpdateAutomatic
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if tx.Info().CSeq == 605 && string(tx.Info().Method.Token()) == updateMethod &&
				event.Kind == sipforge.TransactionReceive {
				close(decided)
			}
		},
	})
	request := sessionWireInvite(f.localContact, f.peerContact, sessionPeerAddress(peer).String(), "UDP",
		updateAllow+sdpField, []byte(fullDescription))
	f.initial = parseDescriptionMessage(t, request)
	f.remote = sessionHeader(f.initial, "From")
	f.send(t, request)
	f.session = sessionServer(t, results)
	sessionSendResponse(t, f.session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
	_, initial := f.readReply(t, 200, sessionHeader(f.initial, "CSeq"))
	f.local = sessionHeader(initial, "To")
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.ackInitial(t, "")
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)

	veto := errors.New("test vetoed automatic UPDATE success")
	blocked, unblock := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	if _, err := endpoint.RegisterModule(sipforge.Module{
		Name: "update-test-veto-inflight-auto-reply",
		TransmitResponse: func(out *sipforge.SendContext) error {
			if out.Message().StatusCode() == 200 && sessionHeader(out.Message(), "CSeq") == "605 UPDATE" {
				close(blocked)
				<-unblock
				return veto
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	f.send(t, f.request(updateMethod, 605, "late-veto", f.peerContact, "", reinviteChangedOffer))
	sessionEvent(t, controls)
	sessionEvent(t, decided)
	answer := pionDescription(t, []byte(reinviteChangedAnswer))
	staged := make(chan error, 1)
	go func() { staged <- f.session.SetAnswer(answer) }()
	sessionEvent(t, blocked)

	deadline := time.NewTimer(sessionTestWait)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		draft, err := f.session.PrepareUpdateResponse(200, "", nil)
		draft.Release()
		if errors.Is(err, sipforge.ErrDialogState) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("automatic UPDATE reply never reached its application deadline")
		}
	}

	release()
	if err := sessionEvent(t, staged); err != nil {
		t.Fatal(err)
	}
	f.readReply(t, 504, "605 UPDATE")
	f.send(t, f.request(updateMethod, 606, "available-after-veto", f.peerContact, "", ""))
	sessionEvent(t, controls)
	f.readReply(t, 200, "606 UPDATE")
}

func TestUpdatePendingRefusalStillRejectsDistinctRequests(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond},
		sipforge.TransactionClient, fullDescription, "")
	f.confirm(t, updateAllow)
	dialog := f.session.Dialog()
	defer dialog.Release()
	endpoint := dialog.Endpoint()
	otherIngress, err := endpoint.StartUDP(sessionLoopback, sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer otherIngress.Release()
	first, second := make(chan struct{}), make(chan struct{})
	unblockFirst, unblockSecond := make(chan struct{}), make(chan struct{})
	releaseFirst := sync.OnceFunc(func() { close(unblockFirst) })
	releaseSecond := sync.OnceFunc(func() { close(unblockSecond) })
	defer releaseFirst()
	defer releaseSecond()
	if _, err := endpoint.RegisterModule(sipforge.Module{
		Name: "update-test-delayed-incoming-refusals",
		TransmitResponse: func(out *sipforge.SendContext) error {
			message := out.Message()
			sequence := sessionHeader(message, "CSeq")
			switch {
			case sequence == "605 UPDATE" && message.StatusCode() == 400:
				close(first)
				<-unblockFirst
			case sequence == "606 UPDATE" && message.StatusCode() == 500:
				close(second)
				<-unblockSecond
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	f.send(t, f.request(updateMethod, 605, "refused-missing-contact", "", "", ""))
	sessionEvent(t, first)
	// Separate ingress owners allow the two response attempts to overlap.
	sessionUDPWrite(t, f.peer, otherIngress.LocalAddr(), f.request(updateMethod, 606, "overlap-refusal", f.peerContact, "", ""))
	sessionEvent(t, second)
	releaseFirst()
	f.readReply(t, 400, "605 UPDATE")
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 400, 605)

	// A refused overlap still owns its own final after the first refusal.
	f.send(t, f.request(updateMethod, 607, "overlap-still-pending", f.peerContact, "", ""))
	_, third := f.readReply(t, 500, "607 UPDATE")
	requireUpdateRetryAfter(t, third)
	releaseSecond()
	_, preceding := f.readReply(t, 500, "606 UPDATE")
	requireUpdateRetryAfter(t, preceding)
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 500, 606)
	sessionNoEvent(t, f.notifications)

	f.send(t, f.request(updateMethod, 608, "available-after-refusals", f.peerContact, "", ""))
	f.requireControl(t, 608, "")
	f.answerUpdate(t, 200, nil)
	f.readReply(t, 200, "608 UPDATE")
}
