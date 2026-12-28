package invite_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReinviteDialogLossSurvivesPendingBYEVeto(t *testing.T) {
	f := establishReinvite(t, sipforge.TransactionTimers{}, sipforge.TransactionClient, invite.SessionOptions{})
	started, unblockBYE, veto := blockAndVetoReinviteBYE(t, f)
	defer unblockBYE()
	invitation := f.outgoing(t, pionDescription(t, []byte(reinviteChangedOffer)), invite.ReinviteOptions{})
	end := sessionPrepareEnd(t, f.session, sip.MethodBye, sessionLocalEnd)
	sent := make(chan error, 1)
	go func() { sent <- end.Send(t.Context()) }()
	sessionEvent(t, started)

	f.send(t, sessionResponse(invitation, 481, "Dialog no longer exists", "", "", ""))
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, invitation, "reinvite-peer")
	if event := sessionEvent(t, f.media); event.Err == nil {
		t.Fatalf("exchange after peer dialog loss = %+v", event)
	}
	unblockBYE()
	if err := sessionEvent(t, sent); err != nil && !errors.Is(err, veto) {
		t.Fatalf("first BYE submission = %v, want the hook error or pending admission", err)
	}

	_, bye := sessionUDPRequest(t, f.peer, sip.MethodBye)
	if reason := sessionHeader(bye, "Reason"); reason != "SIP;cause=481" {
		t.Fatalf("replacement BYE Reason = %q, want SIP cause 481", reason)
	}
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
	ended := sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
	if ended.Cause.Code != 481 || !ended.Cause.Received || ended.Cause.Reason != "Dialog no longer exists" ||
		ended.Response == nil || ended.Response.StatusCode() != 481 {
		t.Fatalf("BYE replaced the original dialog-loss result: %+v", ended)
	}
}

func TestReinviteDeferredCancelSurvivesPendingBYEVeto(t *testing.T) {
	f := establishReinvite(t, sipforge.TransactionTimers{}, sipforge.TransactionClient, invite.SessionOptions{})
	started, unblockBYE, veto := blockAndVetoReinviteBYE(t, f)
	defer unblockBYE()
	invitation := f.outgoing(t, pionDescription(t, []byte(reinviteChangedOffer)), invite.ReinviteOptions{})
	out, err := f.session.PrepareCancelReinvite()
	if err != nil || out != nil {
		out.Release()
		t.Fatalf("deferring CANCEL returned %v, %v", out, err)
	}
	end := sessionPrepareEnd(t, f.session, sip.MethodBye, sessionLocalEnd)
	sent := make(chan error, 1)
	go func() { sent <- end.Send(t.Context()) }()
	sessionEvent(t, started)

	f.send(t, sessionResponse(invitation, 100, "Trying", "", "", ""))
	_, cancel := sessionUDPRequest(t, f.peer, sip.MethodCancel)
	if sessionHeader(cancel, "Via") != sessionHeader(invitation, "Via") {
		t.Fatal("deferred CANCEL used a different branch")
	}
	f.send(t, sessionResponse(cancel, 200, "OK", "", "", ""))
	f.send(t, sessionResponse(invitation, 487, "Request Terminated", "", "", ""))
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, invitation, "reinvite-peer")
	unblockBYE()
	if err := sessionEvent(t, sent); err != nil && !errors.Is(err, veto) {
		t.Fatalf("BYE submission = %v, want the hook error or pending admission", err)
	}
	f.checkSession(t, f.session.Info().Dialog)
	f.checkMedia(t, fullDescription, sessionAnswer)
}

func blockAndVetoReinviteBYE(t *testing.T, f *reinviteFixture) (<-chan struct{}, func(), error) {
	t.Helper()
	started, unblock := make(chan struct{}), make(chan struct{})
	unblockBYE := sync.OnceFunc(func() { close(unblock) })
	veto := errors.New("test rejected the first BYE")
	var block atomic.Bool
	block.Store(true)
	_, err := f.endpoint.RegisterModule(sipforge.Module{
		Name: "reinvite-veto-first-bye",
		TransmitRequest: func(out *sipforge.SendContext) error {
			if out.Message().Method().Kind() == sip.MethodBye && block.Swap(false) {
				close(started)
				<-unblock
				return veto
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return started, unblockBYE, veto
}
