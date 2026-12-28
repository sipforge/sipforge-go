package signaling_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/transport"
)

func TestContextPreservesOwnedValuesAndRelaysCallerCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type key uint8
		const retained key = 1
		const callerOnly key = 2
		owner, cancelOwner := context.WithCancelCause(context.WithValue(t.Context(), retained, "owned"))
		defer cancelOwner(nil)
		values := context.WithValue(context.WithValue(t.Context(), retained, "caller"), callerOnly, "caller only")
		caller, cancelCaller := context.WithCancelCause(values)
		defer cancelCaller(nil)
		deadline := time.Now().Add(time.Minute)
		ctx := signaling.NewContext(owner, caller, caller.Done(), deadline, true)
		if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
			t.Fatalf("snapshot deadline = (%v, %t), want %v", got, ok, deadline)
		}
		if signaling.CallerDone(ctx) != caller.Done() || ctx.Done() != owner.Done() ||
			ctx.Value(retained) != "owned" || ctx.Value(callerOnly) != "caller only" {
			t.Fatal("snapshot did not preserve the distinct cancellation channels and value precedence")
		}
		withoutFallback := ctx.WithValues(nil) //nolint:staticcheck // Exercise clearing the fallback context.
		if withoutFallback.Value(callerOnly) != nil || withoutFallback.Value(retained) != "owned" || ctx.Value(callerOnly) != "caller only" {
			t.Fatal("replacing fallback values changed the original context or lost owner values")
		}

		cause := errors.New("caller ended send")
		cancelCaller(cause)
		observed := make(chan error, 1)
		go func() { observed <- signaling.Cause(ctx) }()
		synctest.Wait()
		select {
		case got := <-observed:
			t.Fatalf("cause returned before owner cancellation was published: %v", got)
		default:
		}

		signaling.WatchCaller(owner, cancelOwner, caller, caller.Done())
		synctest.Wait()
		select {
		case got := <-observed:
			if !errors.Is(got, cause) || !errors.Is(got, context.Canceled) {
				t.Fatalf("relayed cause = %v, want caller's reason and cancellation status", got)
			}
		default:
			t.Fatal("watcher did not publish the caller's cancel cause")
		}
	})
}

func TestDeliveryPublishesFinalResultAfterPending(t *testing.T) {
	var d signaling.Delivery
	if got, pending := d.Outcome(); !pending || got != (transport.SendResult{}) {
		t.Fatalf("initial outcome = (%+v, pending %t)", got, pending)
	}
	terminal := transport.SendResult{Count: 19, Err: errors.New("partial write")}
	d.Finish(terminal)
	if got, pending := d.Outcome(); pending || got != terminal {
		t.Fatalf("terminal outcome = (%+v, pending %t), want %+v", got, pending, terminal)
	}
}
