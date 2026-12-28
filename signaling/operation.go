// Package signaling coordinates delivery of stateful and stateless SIP messages.
package signaling

import (
	"cmp"
	"context"
	"sync/atomic"
	"time"

	"github.com/sipforge/sipforge-go/internal/network"
	"github.com/sipforge/sipforge-go/transport"
)

// Context borrows a caller's values and captured deadline while the embedded
// context owns cancellation. The owner chooses which operations can see the
// caller values.
type Context struct {
	context.Context
	values      context.Context
	callerDone  <-chan struct{}
	deadline    time.Time
	hasDeadline bool
}

// NewContext combines the owned context with a captured caller snapshot.
func NewContext(owned, values context.Context, callerDone <-chan struct{}, deadline time.Time, hasDeadline bool) Context {
	return Context{Context: owned, values: values, callerDone: callerDone, deadline: deadline, hasDeadline: hasDeadline}
}

// WithValues returns a copy with the supplied fallback values.
func (c Context) WithValues(values context.Context) Context {
	c.values = values
	return c
}

// Deadline returns the caller's captured deadline.
func (c Context) Deadline() (time.Time, bool) { return c.deadline, c.hasDeadline }

// Value consults the owner before the caller's values.
func (c Context) Value(key any) any {
	if value := c.Context.Value(key); value != nil {
		return value
	}
	if c.values != nil {
		return c.values.Value(key)
	}
	return nil
}

// CallerDone returns a send context's original cancellation signal.
func CallerDone(ctx context.Context) <-chan struct{} {
	if owned, ok := ctx.(Context); ok {
		return owned.callerDone
	}
	return nil
}

func signaled(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// Cause waits for the owner to publish the caller's cause when the caller
// has canceled. Call it outside transport and admission locks.
func Cause(ctx context.Context) error {
	if signaled(CallerDone(ctx)) {
		<-ctx.Done()
	}
	return cmp.Or(context.Cause(ctx), context.Canceled)
}

// WatchCaller relays cancellation to child until child ends. Call it once
// per owned operation. The owner cancels child on rejection and when
// admitted work ends.
func WatchCaller(child context.Context, cancel context.CancelCauseFunc, caller context.Context, done <-chan struct{}) {
	if done == nil {
		return
	}
	go func() {
		select {
		case <-done:
			if child.Err() == nil {
				cancel(network.Cancellation(caller))
			}
		case <-child.Done():
		}
	}()
}

// Delivery publishes the final result of an admitted operation. The zero
// value represents a result that is still pending.
type Delivery struct {
	result atomic.Pointer[transport.SendResult]
}

// Finish publishes the result. Call it once from the terminal owner.
func (d *Delivery) Finish(result transport.SendResult) { d.result.Store(&result) }

// Outcome returns the local result and whether work is still pending.
func (d *Delivery) Outcome() (transport.SendResult, bool) {
	if result := d.result.Load(); result != nil {
		return *result, false
	}
	return transport.SendResult{}, true
}
