package invite_test

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestInfoResultWaitsForFinalMatchingDialog(t *testing.T) {
	rejected := make(chan sipforge.TransactionEvent, 1)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 200 * time.Millisecond}, sipforge.TransactionClient, invite.SessionOptions{
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if string(tx.Info().Method.Token()) == "INFO" && event.Kind == sipforge.TransactionReceive && event.Err != nil {
				rejected <- event
			}
		},
	})
	key := f.session.Info().Dialog
	out, err := f.session.PrepareInfo(key)
	if err != nil {
		t.Fatal(err)
	}
	completed := make(chan invite.InfoResult, 2)
	if err := f.session.SendInfo(t.Context(), out, func(_ *invite.Session, result invite.InfoResult) { completed <- result }); err != nil {
		out.Release()
		t.Fatal(err)
	}
	_, request := readInfoRequest(t, f)
	bad := reliableResponse(request, 403, "", "", "", "")
	bad = bytes.Replace(bad, []byte("Call-ID: "+key.CallID), []byte("Call-ID: different-info-dialog@example.test"), 1)
	f.send(t, bad)
	if event := sessionEvent(t, rejected); event.StatusCode != 403 || event.State == sipforge.TransactionCompleted {
		t.Fatalf("mismatched final diagnostic = %+v", event)
	}
	sessionNoEvent(t, completed)
	f.send(t, reliableResponse(request, 200, "", "", "", ""))
	requireInfoResult(t, sessionEvent(t, completed), key, request, 200, "")
	sessionNoEvent(t, completed)
}

func TestInfoWireCannotIntroduceManagedPackageOnOrdinarySend(t *testing.T) {
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 200 * time.Millisecond}, sipforge.TransactionClient, invite.SessionOptions{})
	mutated := make(chan struct{}, 1)
	_, err := f.endpoint.RegisterModule(sipforge.Module{
		Name: "ordinary-info-package-mutation",
		TransmitRequest: func(out *sipforge.SendContext) error {
			if string(out.Message().Method().Token()) != "INFO" {
				return nil
			}
			row, err := sip.NewGenericHeader([]byte("Info-Package"), []byte("trickle-ice"))
			if err != nil {
				return err
			}
			if err := out.Message().AppendHeader(row); err != nil {
				return err
			}
			mutated <- struct{}{}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.session.PrepareInfo(sipforge.DialogKey{})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan invite.InfoResult, 1)
	err = f.session.SendInfo(t.Context(), out, func(_ *invite.Session, result invite.InfoResult) { results <- result })
	if err != nil {
		out.Release()
	} else {
		err = sessionEvent(t, results).Err
	}
	if !errors.Is(err, invite.ErrInvalidTrickleICE) {
		t.Fatalf("INFO with an introduced managed package returned %v", err)
	}
	sessionEvent(t, mutated)
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
}
