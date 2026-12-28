package invite_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
)

type trickleInfoReentrantContext struct {
	context.Context
	visit func()
}

func (c trickleInfoReentrantContext) Value(key any) any {
	c.visit()
	return c.Context.Value(key)
}

func TestTrickleMediaExplicitRepeatRetriesAnUnwrittenINFO(t *testing.T) {
	finished := make(chan struct{}, 2)
	f := startTrickleInfoClient(t, invite.SessionOptions{
		RecvInfo: []string{trickleICEOption},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if string(tx.Info().Method.Token()) == "INFO" && event.Kind == sipforge.TransactionReceive && event.StatusCode == 200 {
				finished <- struct{}{}
			}
		},
	}, false, true)
	key := f.confirm(t, "Supported: trickle-ice\r\nRecv-Info: trickle-ice\r\n")
	var vetoed atomic.Bool
	veto := errors.New("test veto before candidate INFO transmission")
	_, err := f.endpoint.RegisterModule(sipforge.Module{
		Name: "test-trickle-info-pre-admission-veto",
		TransmitRequest: func(out *sipforge.SendContext) error {
			if string(out.Message().Method().Token()) == "INFO" && vetoed.CompareAndSwap(false, true) {
				return veto
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	report := localTrickleAdditions(trickleLocalB)
	ctx := trickleInfoReentrantContext{Context: t.Context(), visit: func() { f.session.TrickleInfo() }}
	if err := f.session.QueueTrickle(ctx, key, report); err != nil {
		t.Fatal(err)
	}
	if !vetoed.Load() {
		t.Fatal("local UDP candidate INFO did not reach the transmit veto")
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)

	if err := f.session.QueueTrickle(t.Context(), key, report); err != nil {
		t.Fatal(err)
	}
	_, sent := readInfoRequest(t, f.reinviteFixture)
	requireOutgoingTrickleCandidates(t, sent, trickleLocalA, trickleLocalB)
	f.send(t, reliableResponse(sent, 200, "", "", "", ""))
	sessionEvent(t, finished)

	if err := f.session.QueueTrickle(t.Context(), key, report); err != nil {
		t.Fatal(err)
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
}
