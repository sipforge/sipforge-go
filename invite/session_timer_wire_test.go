package invite_test

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSessionTimerRejectsChangedEncodedNegotiation(t *testing.T) {
	options := invite.SessionTimerOptions{Policy: invite.SessionTimerSupported, Interval: 120 * time.Second}
	changed, err := sip.NewGenericHeader([]byte("x"), []byte("180;refresher=uas"))
	if err != nil {
		t.Fatal(err)
	}
	t.Run("request", func(t *testing.T) {
		e, service := sessionEndpoint(t, sipforge.TransactionTimers{})
		if err := service.EnableSessionTimers(); err != nil {
			t.Fatal(err)
		}
		transport, peer := sessionUDP(t, e)
		session, _, _ := sessionClient(t, e, service, transport, peer, invite.SessionOptions{SessionTimer: options})
		var edit atomic.Bool
		edit.Store(true)
		if _, err := e.RegisterModule(sipforge.Module{Name: "test-timer-request-wire", TransmitRequest: func(out *sipforge.SendContext) error {
			if edit.Load() && out.Message().Method().Kind() == sip.MethodInvite {
				return out.Message().AppendHeader(changed)
			}
			return nil
		}}); err != nil {
			t.Fatal(err)
		}
		out, err := session.PrepareInvite(nil)
		if err != nil {
			t.Fatal(err)
		}
		defer out.Release()
		_, pending, err := session.SendInvite(t.Context(), out, transport, sessionPeerAddress(peer), invite.ClientSendOptions{})
		if pending || !errors.Is(err, invite.ErrInvalidSessionTimer) || out.Message() == nil || session.Info().State != invite.Null {
			t.Fatalf("edited INVITE admission = pending %v, error %v, session %v", pending, err, session.Info().State)
		}
		sessionUDPQuiet(t, peer, 25*time.Millisecond)
		edit.Store(false)
		request := sessionSendInvite(t, session, nil, transport, peer)
		requireSessionTimerFields(t, request, "120", "90", "")
	})
	t.Run("response", func(t *testing.T) {
		f := openSessionTimerPeer(t, sipforge.TransactionTimers{}, options, sipforge.TransactionServer,
			"Supported: timer\r\nSession-Expires: 120\r\n", false)
		var edit atomic.Bool
		edit.Store(true)
		if _, err := f.endpoint.RegisterModule(sipforge.Module{Name: "test-timer-response-wire", TransmitResponse: func(out *sipforge.SendContext) error {
			if edit.Load() && out.Message().StatusCode() == 200 {
				return out.Message().AppendHeader(changed)
			}
			return nil
		}}); err != nil {
			t.Fatal(err)
		}
		out := f.prepareServerSuccess(t)
		defer out.Release()
		_, pending, err := f.session.SendResponse(t.Context(), out)
		if pending || !errors.Is(err, invite.ErrInvalidSessionTimer) || out.Message() == nil {
			t.Fatalf("edited INVITE success admission = pending %v, error %v", pending, err)
		}
		f.clock.assertIdle(t)
		edit.Store(false)
		response := f.sendServerSuccess(t, f.prepareServerSuccess(t))
		requireSessionTimerFields(t, response, "120", "", "uac")
		sessionState(t, f.states, invite.Null, invite.Connecting)
		f.ackServer(t)
	})
}

func TestSessionTimerExpiryRetainsLocalRefreshError(t *testing.T) {
	options := invite.SessionTimerOptions{Policy: invite.SessionTimerSupported, Interval: 90 * time.Second}
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{}, options, sipforge.TransactionClient, "", false)
	f.confirmClient(t, timerAllowUpdate+"Session-Expires: 90;refresher=uac\r\n")
	veto := errors.New("test refresh write veto")
	if _, err := f.endpoint.RegisterModule(sipforge.Module{Name: "test-timer-local-error", TransmitRequest: func(out *sipforge.SendContext) error {
		if string(out.Message().Method().Token()) == "UPDATE" {
			return veto
		}
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	f.clock.advanceNext(t)
	f.clock.advanceNext(t)
	bye := f.read(t, "BYE")
	requireTimerBYECause(t, bye, 408)
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
	ended := sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
	if ended.Cause.Code != 408 || !errors.Is(ended.Cause.Err, veto) || !errors.Is(ended.Cause.Err, sipforge.ErrTransactionTimeout) {
		t.Fatalf("timer expiry cause = %+v", ended.Cause)
	}
}
