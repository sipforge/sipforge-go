package event_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

type reentrantNotifierContext struct {
	context.Context
	notifier   *event.Notifier
	afterCalls atomic.Int32
	stopped    chan struct{}
}

func (c *reentrantNotifierContext) Deadline() (time.Time, bool) {
	c.notifier.Info()
	return c.Context.Deadline()
}

func (c *reentrantNotifierContext) Done() <-chan struct{} {
	c.notifier.Info()
	return c.Context.Done()
}

func (c *reentrantNotifierContext) Value(any) any {
	c.notifier.Info()
	return nil
}

func (c *reentrantNotifierContext) AfterFunc(run func()) func() bool {
	c.afterCalls.Add(1)
	c.notifier.Info()
	stop := context.AfterFunc(c.Context, run)
	return func() bool {
		c.notifier.Info()
		stopped := stop()
		c.stopped <- struct{}{}
		return stopped
	}
}

func TestNotifierCallerContextMayReenterOnResponseAndNotify(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{})
	caller, stop := context.WithCancel(t.Context())
	defer stop()
	ctx := &reentrantNotifierContext{Context: caller, notifier: f.notifier, stopped: make(chan struct{}, 2)}
	if err := f.notifier.RespondSubscribe(ctx, event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	f.expectResponse(t, 200, 33)
	f.initialFinal(t, 200)
	out, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Active})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.notifier.SendNotify(ctx, out, f.sendOptions()); err != nil {
		out.Release()
		t.Fatal(err)
	}
	notify := f.expectNotify(t)
	f.state(t, event.Active)
	f.replyNotify(t, notify, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	for range 2 {
		waitEventValue(t, ctx.stopped)
	}
	if calls := ctx.afterCalls.Load(); calls != 2 {
		t.Fatalf("notifier registered %d caller cancellation hooks, want 2", calls)
	}
}

func TestNotifierCallerContextMayReenterOnDiscardedStagedNotify(t *testing.T) {
	caller, stop := context.WithCancel(t.Context())
	defer stop()
	type staged struct {
		ctx *reentrantNotifierContext
		err error
	}
	result := make(chan staged, 1)
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		OnRefresh: func(n *event.Notifier, _ event.RefreshEvent) event.SubscribeResponse {
			ctx := &reentrantNotifierContext{Context: caller, notifier: n, stopped: make(chan struct{}, 1)}
			out, err := n.PrepareNotify(event.NotifyOptions{})
			if err == nil {
				err = n.SendNotify(ctx, out, event.NotifySendOptions{})
				if err != nil {
					out.Release()
				}
			}
			result <- staged{ctx: ctx, err: err}
			return event.SubscribeResponse{StatusCode: 403}
		},
	})
	accepted := f.establish(t, event.Active)
	to := eventValue(t, accepted, sip.HeaderTo)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(34, to, notifierEventIdentity, "50", ""))
	f.expectResponse(t, 403, 34)
	f.observe(t, sipforge.TransactionServer, "SUBSCRIBE", sipforge.TransactionTransmit, 403)
	got := waitEventValue(t, result)
	if got.err != nil || got.ctx.afterCalls.Load() != 1 {
		t.Fatalf("staging returned %v and registered %d caller hooks", got.err, got.ctx.afterCalls.Load())
	}
	waitEventValue(t, got.ctx.stopped)
	requireQuietSubscribePeer(t, f.peer)
}
