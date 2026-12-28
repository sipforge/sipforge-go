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

func TestReliablePRACKWireRejectsChangedRAck(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 250 * time.Millisecond})
	if err := service.EnableReliableProgress(); err != nil {
		t.Fatal(err)
	}
	transport, peer := sessionUDP(t, endpoint)
	var replace atomic.Bool
	replace.Store(true)
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "reliable-prack-wire-correlation",
		TransmitRequest: func(out *sipforge.SendContext) error {
			message := out.Message()
			if string(message.Method().Token()) != "PRACK" || !replace.Swap(false) {
				return nil
			}
			index, _, present := message.FindHeaderByName([]byte("RAck"), nil, 0)
			if !present {
				return sipforge.ErrInvalidTransaction
			}
			altered, err := sip.NewGenericHeader([]byte("RAck"), []byte("301 314 INVITE"))
			if err != nil {
				return err
			}
			return message.ReplaceHeader(index, altered)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	media := make(chan invite.ExchangeResult, 4)
	session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		Reliability: invite.ReliabilitySupported,
		OnExchange:  func(_ *invite.Session, event invite.ExchangeResult) { media <- event },
	})
	invitation := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
	response := reliableProvisional(invitation, 183, "prack-wire", contact, 300, sessionAnswer)
	sessionUDPWrite(t, peer, transport.LocalAddr(), response)
	if event := sessionEvent(t, media); !errors.Is(event.Err, sipforge.ErrInvalidTransaction) {
		t.Fatalf("changed RAck outcome = %+v, want invalid transaction", event)
	}
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
	sessionUDPWrite(t, peer, transport.LocalAddr(), response)
	to := sessionHeader(invitation, "To") + ";tag=prack-wire"
	_, prack := readReliablePRACK(t, peer, invitation, 300, to, contact)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(prack, 200, "OK", "", "", ""))
	completed := sessionEvent(t, media)
	if completed.Err != nil || completed.Preview {
		t.Fatalf("retried PRACK outcome = %+v, want success", completed)
	}
	requireDescription(t, completed.Remote, []byte(sessionAnswer))
}

func TestReliableProgressWireRejectsGenericRequireOnOrdinaryResponse(t *testing.T) {
	failures := make(chan error, 1)
	f := newReliableProgressServer(t, sipforge.TransactionTimers{}, invite.SessionOptions{
		Reliability: invite.ReliabilitySupported,
		OnTransaction: func(_ *invite.Session, _ *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.Kind == sipforge.TransactionTransportFailure && event.AttemptedStatusCode == 183 {
				failures <- event.Err
			}
		},
	}, "Supported: 100rel\r\n", fullDescription)
	dialog := f.session.Dialog()
	defer dialog.Release()
	var add atomic.Bool
	add.Store(true)
	_, err := dialog.Endpoint().RegisterModule(sipforge.Module{
		Name: "reliable-wire-unexpected-generic-require",
		TransmitResponse: func(out *sipforge.SendContext) error {
			if out.Message().StatusCode() == 183 && add.Swap(false) {
				row, err := sip.NewGenericHeader([]byte("Require"), []byte("100rel"))
				if err != nil {
					return err
				}
				return out.Message().AppendHeader(row)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	description := pionDescription(t, []byte(sessionAnswer))
	out, err := f.session.PrepareResponse(183, "", description)
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err := f.session.SendResponse(t.Context(), out)
	if err == nil {
		err = result.Err
		if pending {
			err = sessionEvent(t, failures)
		}
	} else {
		out.Release()
	}
	if !errors.Is(err, sipforge.ErrInvalidTransaction) {
		t.Fatalf("changed Require outcome = %v, want invalid transaction", err)
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	f.respond(t, 183, description)
	_, response, _ := f.readInitialProgress(t, 183, false)
	requireReinviteSDP(t, response, sessionAnswer)
}
