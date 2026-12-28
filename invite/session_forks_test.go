package invite_test

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func sessionForkResponse(t *testing.T, events <-chan invite.StateEvent, from, to invite.State, tag string) invite.StateEvent {
	t.Helper()
	event := sessionState(t, events, from, to)
	if event.Response == nil {
		t.Fatalf("progress for branch %q has no response snapshot", tag)
	}
	message, err := event.Response.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if got := sessionHeader(message, "To"); !strings.HasSuffix(got, ";tag="+tag) {
		t.Fatalf("received branch To = %q, want tag %q", got, tag)
	}
	return event
}

func sessionForkContact(peer *net.UDPConn, tag string) string {
	return "sip:" + tag + "@" + sessionPeerAddress(peer).String()
}

func sessionAssertMethodTarget(t *testing.T, wire []byte, method, target string) {
	t.Helper()
	if !bytes.HasPrefix(wire, []byte(method+" "+target+" SIP/2.0\r\n")) {
		t.Fatalf("request does not target %s %s:\n%s", method, target, wire)
	}
}

func TestSessionForkSelectsSecondRingingBranchAndEndsLateSuccess(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 90 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 16)
	exchanges := make(chan invite.ExchangeResult, 4)
	session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState:    func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnExchange: func(_ *invite.Session, event invite.ExchangeResult) { exchanges <- event },
	})
	initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	contactA, contactB := sessionForkContact(peer, "fork-a"), sessionForkContact(peer, "fork-b")
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 180, "Ringing", "fork-a", contactA, ""))
	sessionForkResponse(t, states, invite.Calling, invite.Early, "fork-a")
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 180, "Ringing", "fork-b", contactB, ""))
	sessionForkResponse(t, states, invite.Early, invite.Early, "fork-b")
	previewA := strings.Replace(sessionAnswer, "44500", "44504", 1)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 183, "Session Progress", "fork-a", contactA, previewA))
	preview := sessionEvent(t, exchanges)
	if !preview.Preview || preview.Err != nil {
		t.Fatalf("first branch did not expose a preview: %+v", preview)
	}
	requireDescription(t, preview.Remote, []byte(previewA))
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 183, "Session Progress", "fork-b", contactB, sessionAnswer))

	finalB := strings.Replace(sessionAnswer, "44500", "44508", 1)
	successB := sessionResponse(initial, 200, "OK", "fork-b", contactB, finalB)
	sessionUDPWrite(t, peer, transport.LocalAddr(), successB)
	sessionForkResponse(t, states, invite.Early, invite.Connecting, "fork-b")
	primaryWire, primaryACK := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, primaryACK, initial, "fork-b")
	sessionAssertMethodTarget(t, primaryWire, "ACK", contactB)
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	committed := sessionEvent(t, exchanges)
	if committed.Preview || committed.Err != nil {
		t.Fatalf("winning branch did not commit its exchange: %+v", committed)
	}
	requireDescription(t, committed.Remote, []byte(sessionAnswer))

	successA := sessionResponse(initial, 200, "OK", "fork-a", contactA, sessionAnswer)
	sessionUDPWrite(t, peer, transport.LocalAddr(), successA)
	abandonedWire, abandonedACK := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, abandonedACK, initial, "fork-a")
	sessionAssertMethodTarget(t, abandonedWire, "ACK", contactA)
	if sessionHeader(primaryACK, "Via") == sessionHeader(abandonedACK, "Via") {
		t.Fatal("successful branches shared their ACK branch")
	}
	byeWire, bye := sessionUDPRequest(t, peer, sip.MethodBye)
	sessionAssertMethodTarget(t, byeWire, "BYE", contactA)
	if !strings.HasSuffix(sessionHeader(bye, "To"), ";tag=fork-a") || sessionHeader(bye, "Call-ID") != sessionHeader(initial, "Call-ID") {
		t.Fatalf("late-success BYE did not use abandoned branch: %q", byeWire)
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(bye, 200, "OK", "", "", ""))
	for _, replay := range []struct{ response, ack []byte }{{successA, abandonedWire}, {successB, primaryWire}} {
		sessionUDPWrite(t, peer, transport.LocalAddr(), replay.response)
		got, _ := sessionUDPRequest(t, peer, sip.MethodAck)
		if !bytes.Equal(got, replay.ack) {
			t.Fatalf("fork ACK replay changed:\n%s\nwant:\n%s", got, replay.ack)
		}
	}
	if info := session.Info(); info.State != invite.Confirmed || info.Dialog.RemoteTag != "fork-b" || !info.Participating {
		t.Fatalf("abandoned branch changed the primary: %+v", info)
	}
	sessionUDPQuiet(t, peer, 30*time.Millisecond)
	sessionNoEvent(t, exchanges)
	sessionNoEvent(t, states)
}

func TestSessionForkClaimedEarlySuccessIsDeliveredForIndependentACK(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	primaryContact, claimedContact := sessionForkContact(peer, "primary"), sessionForkContact(peer, "owned")
	type forkClaim struct {
		dialog *sipforge.Dialog
		err    error
	}
	claims := make(chan forkClaim, 4)
	dialog, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText:   []byte("<sip:caller@example.test>"),
		RemoteText:  []byte("<sip:callee@example.test>"),
		ContactText: []byte("<sip:caller@" + transport.LocalAddr().String() + ">"),
		TargetText:  []byte(primaryContact),
		OnEarlyFork: func(origin *sipforge.Dialog, in *sipforge.ReceiveContext) {
			branch, err := origin.Fork(in)
			claims <- forkClaim{branch, err}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dialog.Release()
	states := make(chan invite.StateEvent, 16)
	session, err := service.NewClient(dialog, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Release()
	out, err := session.PrepareInvite(pionDescription(t, []byte(fullDescription)))
	if err != nil {
		t.Fatal(err)
	}
	type matchedSuccess struct {
		dialog *sipforge.Dialog
		tx     *sipforge.Transaction
		err    error
	}
	matches := make(chan matchedSuccess, 4)
	options := invite.ClientSendOptions{InviteClientOptions: sipforge.InviteClientOptions{
		OnResponse: func(tx *sipforge.Transaction, in *sipforge.ReceiveContext) {
			if in.Message().StatusCode() != 200 {
				return
			}
			branch := in.Dialog()
			if branch == nil {
				matches <- matchedSuccess{err: fmt.Errorf("success had no associated dialog")}
				return
			}
			if branch.Info().Key.RemoteTag != "owned" {
				branch.Release()
				return
			}
			if !in.InviteForkClaimed() {
				branch.Release()
				matches <- matchedSuccess{err: fmt.Errorf("owned dialog lost its application claim")}
				return
			}
			matches <- matchedSuccess{dialog: branch, tx: tx.Retain()}
		},
	}}
	result, pending, err := session.SendInvite(t.Context(), out, transport, sessionPeerAddress(peer), options)
	if err != nil {
		out.Release()
		t.Fatal(err)
	}
	if !pending && result.Err != nil {
		t.Fatal(result.Err)
	}
	_, initial := sessionUDPRequest(t, peer, sip.MethodInvite)
	sessionState(t, states, invite.Null, invite.Calling)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 180, "Ringing", "primary", primaryContact, ""))
	sessionForkResponse(t, states, invite.Calling, invite.Early, "primary")
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 180, "Ringing", "owned", claimedContact, ""))
	claim := sessionEvent(t, claims)
	if claim.err != nil || claim.dialog == nil {
		t.Fatalf("early branch could not be claimed: %+v", claim)
	}
	defer claim.dialog.Release()
	if info := claim.dialog.Info(); info.Key.RemoteTag != "owned" || info.State != sipforge.DialogEarly {
		t.Fatalf("claimed early branch = %+v", info)
	}
	if unexpected := service.FindSession(claim.dialog); unexpected != nil {
		unexpected.Release()
		t.Fatal("claiming a dialog automatically created a second INVITE session")
	}
	claimedSuccess := sessionResponse(initial, 200, "OK", "owned", claimedContact, sessionAnswer)
	for range 2 {
		sessionUDPWrite(t, peer, transport.LocalAddr(), claimedSuccess)
		matched := sessionEvent(t, matches)
		if matched.err != nil || matched.dialog == nil || matched.tx == nil {
			t.Fatalf("claimed success delivery = %+v", matched)
		}
		t.Cleanup(matched.dialog.Release)
		t.Cleanup(matched.tx.Release)
		if info := matched.dialog.Info(); info.Key != claim.dialog.Info().Key || info.State != sipforge.DialogConfirmed {
			t.Fatalf("claimed success associated with the wrong dialog: %+v", info)
		}
		sessionUDPQuiet(t, peer, 25*time.Millisecond)
		sessionNoEvent(t, states)
		if info := session.Info(); info.State != invite.Early || info.Dialog.RemoteTag != "primary" {
			t.Fatalf("claimed success advanced the primary session: %+v", info)
		}
		ack, err := matched.dialog.PrepareSuccessACK(matched.tx)
		if err != nil {
			t.Fatal(err)
		}
		result, pending, err := matched.dialog.SendSuccessACK(t.Context(), ack, transport, sessionPeerAddress(peer), nil)
		if err != nil {
			ack.Release()
			t.Fatal(err)
		}
		if !pending && result.Err != nil {
			t.Fatal(result.Err)
		}
		wire, request := sessionUDPRequest(t, peer, sip.MethodAck)
		sessionACKIdentity(t, request, initial, "owned")
		sessionAssertMethodTarget(t, wire, "ACK", claimedContact)
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 200, "OK", "primary", primaryContact, sessionAnswer))
	sessionForkResponse(t, states, invite.Early, invite.Connecting, "primary")
	_, primaryACK := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, primaryACK, initial, "primary")
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	sessionNoEvent(t, claims)
	sessionNoEvent(t, states)
}

func TestSessionForkEarlyBranchesRetireOnFailureOrOriginalTimerM(t *testing.T) {
	for _, successful := range []bool{false, true} {
		t.Run(fmt.Sprintf("success=%v", successful), func(t *testing.T) {
			t1 := 18 * time.Millisecond
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: t1, T2: 90 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
			states := make(chan invite.StateEvent, 16)
			retired := make(chan time.Time, 2)
			session, dialog, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
				OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
				OnTransaction: func(_ *invite.Session, _ *sipforge.Transaction, event sipforge.TransactionEvent) {
					if event.State == sipforge.TransactionDestroyed {
						retired <- time.Now()
					}
				},
			})
			initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
			sessionState(t, states, invite.Null, invite.Calling)
			contacts := []string{sessionForkContact(peer, "fork-a"), sessionForkContact(peer, "fork-b")}
			tags := []string{"fork-a", "fork-b"}
			for i, tag := range tags {
				sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 180, "Ringing", tag, contacts[i], ""))
				from := invite.Calling
				if i > 0 {
					from = invite.Early
				}
				sessionForkResponse(t, states, from, invite.Early, tag)
			}
			var holds []*sipforge.Dialog
			for _, tag := range tags {
				key := dialog.Info().Key
				key.RemoteTag = tag
				held := endpoint.FindDialog(key)
				if held == nil {
					t.Fatalf("early branch %s has no live dialog", tag)
				}
				t.Cleanup(held.Release)
				holds = append(holds, held)
			}
			if successful {
				final := sessionResponse(initial, 200, "OK", tags[0], contacts[0], sessionAnswer)
				start := time.Now()
				sessionUDPWrite(t, peer, transport.LocalAddr(), final)
				sessionForkResponse(t, states, invite.Early, invite.Connecting, tags[0])
				ack, _ := sessionUDPRequest(t, peer, sip.MethodAck)
				sessionState(t, states, invite.Connecting, invite.Confirmed)
				sessionUDPQuiet(t, peer, 360*time.Millisecond)
				if state := holds[1].Info().State; state != sipforge.DialogEarly {
					t.Fatalf("unanswered branch retired before M: state %v", state)
				}
				sessionUDPWrite(t, peer, transport.LocalAddr(), final)
				replay, _ := sessionUDPRequest(t, peer, sip.MethodAck)
				if !bytes.Equal(ack, replay) {
					t.Fatalf("primary ACK replay changed: %q, want %q", replay, ack)
				}
				select {
				case at := <-retired:
					if elapsed := at.Sub(start); elapsed+20*time.Millisecond < 64*t1 {
						t.Fatalf("INVITE retired at %v, want %v", elapsed, 64*t1)
					}
				case <-time.After(time.Until(start.Add(64*t1 + 230*time.Millisecond))):
					t.Fatal("repeated successful response extended the original Timer M")
				}
			} else {
				sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 486, "Busy Here", tags[0], "", ""))
				sessionUDPRequest(t, peer, sip.MethodAck)
				sessionState(t, states, invite.Early, invite.Disconnected)
			}
			for i, held := range holds {
				info := held.Info()
				if successful && i == 0 {
					if info.State != sipforge.DialogConfirmed || session.Info().State != invite.Confirmed {
						t.Fatalf("original M changed the confirmed branch: %+v", info)
					}
					continue
				}
				if info.State != sipforge.DialogTerminated || info.Key.RemoteTag != tags[i] {
					t.Fatalf("held early branch %s did not retain its terminated snapshot: %+v", tags[i], info)
				}
				if found := endpoint.FindDialog(info.Key); found != nil {
					found.Release()
					t.Fatalf("terminated early branch %s remained registered", tags[i])
				}
			}
			sessionNoEvent(t, states)
		})
	}
}

func TestSessionForkLateOfferIsRejectedIndependentlyAndReplayed(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 100 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	answer := pionDescription(t, []byte(sessionAnswer))
	answerResults := make(chan error, 4)
	session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnOfferDetail: func(s *invite.Session, event invite.OfferEvent) {
			if event.Dialog.RemoteTag != "primary" {
				answerResults <- fmt.Errorf("late offer was exposed as a primary offer: %+v", event.Dialog)
				return
			}
			answerResults <- s.SetAnswer(answer)
		},
	})
	initial := sessionSendInvite(t, session, nil, transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	primaryContact, lateContact := sessionForkContact(peer, "primary"), sessionForkContact(peer, "late")
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 200, "OK", "primary", primaryContact, fullDescription))
	sessionForkResponse(t, states, invite.Calling, invite.Connecting, "primary")
	if err := sessionEvent(t, answerResults); err != nil {
		t.Fatal(err)
	}
	_, primaryACK := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, primaryACK, initial, "primary")
	sessionBody(t, primaryACK, sessionAnswer)
	sessionState(t, states, invite.Connecting, invite.Confirmed)

	timing := "t=3450010000 3450017200\r\nr=604800 3600 0 90000\r\n"
	lateDescription := strings.Replace(fullDescription, "t=0 0\r\n", timing, 1)
	success := sessionResponse(initial, 200, "OK", "late", lateContact, lateDescription)
	sessionUDPWrite(t, peer, transport.LocalAddr(), success)
	wire, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, initial, "late")
	sessionAssertMethodTarget(t, wire, "ACK", lateContact)
	if ack.Body() == nil || !bytes.Contains(ack.Body().Bytes(), []byte(timing)) {
		t.Fatalf("late-offer ACK did not preserve the offered timing:\n%s", wire)
	}
	rejection := pionDescription(t, ack.Body().Bytes())
	offer := pionDescription(t, []byte(lateDescription))
	if len(rejection.MediaDescriptions) != len(offer.MediaDescriptions) || rejection.Origin == offer.Origin {
		t.Fatalf("late-offer ACK has no independent answer for every medium: %+v", rejection)
	}
	for i, medium := range rejection.MediaDescriptions {
		if medium.MediaName.Media != offer.MediaDescriptions[i].MediaName.Media || medium.MediaName.Port.Value != 0 {
			t.Fatalf("late-offer ACK did not reject medium %d: %+v", i, medium.MediaName)
		}
	}
	byeWire, bye := sessionUDPRequest(t, peer, sip.MethodBye)
	sessionAssertMethodTarget(t, byeWire, "BYE", lateContact)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(bye, 200, "OK", "", "", ""))
	sessionUDPWrite(t, peer, transport.LocalAddr(), success)
	replay, _ := sessionUDPRequest(t, peer, sip.MethodAck)
	if !bytes.Equal(replay, wire) {
		t.Fatalf("late-offer ACK replay changed:\n%s\nwant:\n%s", replay, wire)
	}
	if info := session.Info(); info.State != invite.Confirmed || info.Dialog.RemoteTag != "primary" || !info.Participating {
		t.Fatalf("late offer changed the primary: %+v", info)
	}
	sessionNoEvent(t, answerResults)
	sessionNoEvent(t, states)
}

func TestSessionForkUsageLimitDisposesUnusableSuccessAndKeepsPrimaryEligible(t *testing.T) {
	const usageLimit = 3
	endpoint, service := sessionEndpointWithUsageLimit(t, usageLimit)
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 16)
	session, originating, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	primaryContact, fullContact := sessionForkContact(peer, "primary"), sessionForkContact(peer, "at-capacity")
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 180, "Ringing", "primary", primaryContact, ""))
	sessionForkResponse(t, states, invite.Calling, invite.Early, "primary")
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 180, "Ringing", "at-capacity", fullContact, ""))
	sessionForkResponse(t, states, invite.Early, invite.Early, "at-capacity")
	key := originating.Info().Key
	key.RemoteTag = "at-capacity"
	saturated := endpoint.FindDialog(key)
	if saturated == nil {
		t.Fatal("second early branch has no registered dialog")
	}
	defer saturated.Release()
	options := sipforge.DialogUsageOptions{
		Method:  sip.MethodOptions,
		Receive: func(*sipforge.Dialog, *sipforge.ReceiveContext) bool { return false },
	}
	for range usageLimit {
		usage, err := saturated.AddUsage(options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(usage.Release)
	}
	if extra, err := saturated.AddUsage(options); !errors.Is(err, sipforge.ErrEndpointCapacity) {
		extra.Release()
		t.Fatalf("fork did not reach usage capacity: %v", err)
	}

	success := sessionResponse(initial, 200, "OK", "at-capacity", fullContact, sessionAnswer)
	sessionUDPWrite(t, peer, transport.LocalAddr(), success)
	failedSelection := sessionForkResponse(t, states, invite.Early, invite.Early, "at-capacity")
	if !errors.Is(failedSelection.Cause.Err, sipforge.ErrEndpointCapacity) {
		t.Fatalf("unusable successful branch did not report usage capacity: %+v", failedSelection.Cause)
	}
	wire, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, initial, "at-capacity")
	sessionAssertMethodTarget(t, wire, "ACK", fullContact)
	byeWire, bye := sessionUDPRequest(t, peer, sip.MethodBye)
	sessionAssertMethodTarget(t, byeWire, "BYE", fullContact)
	if got := sessionHeader(bye, "To"); !strings.HasSuffix(got, ";tag=at-capacity") {
		t.Fatalf("disposal BYE followed the wrong branch: %q", got)
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(bye, 200, "OK", "", "", ""))
	sessionUDPWrite(t, peer, transport.LocalAddr(), success)
	replay, _ := sessionUDPRequest(t, peer, sip.MethodAck)
	if !bytes.Equal(replay, wire) {
		t.Fatalf("unusable branch ACK replay changed:\n%s\nwant:\n%s", replay, wire)
	}
	if info := session.Info(); info.State != invite.Early || info.Dialog.RemoteTag != "primary" {
		t.Fatalf("unusable successful branch advanced the primary session: %+v", info)
	}
	sessionNoEvent(t, states)

	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 200, "OK", "primary", primaryContact, sessionAnswer))
	sessionForkResponse(t, states, invite.Early, invite.Connecting, "primary")
	primaryWire, primaryACK := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, primaryACK, initial, "primary")
	sessionAssertMethodTarget(t, primaryWire, "ACK", primaryContact)
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	if info := session.Info(); !info.Participating || info.Dialog.RemoteTag != "primary" {
		t.Fatalf("usable fork did not establish the primary: %+v", info)
	}
}
