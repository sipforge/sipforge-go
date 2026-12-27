package registration

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type registrationReentrantContext struct {
	context.Context
	client  *Client
	calls   atomic.Uint32
	blocked atomic.Bool
}

func (c *registrationReentrantContext) Value(key any) any {
	c.calls.Add(1)
	done := make(chan struct{})
	go func() {
		c.client.Info()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		// If Info is blocked by a lock held by our caller, return so the
		// test can observe the error and release the endpoint normally.
		c.blocked.Store(true)
	}
	return c.Context.Value(key)
}

func TestRegistrationRefreshContextCanReenterClient(t *testing.T) {
	fixture := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	options.Contacts = registrationTestContacts(t, "<sip:device@example.test>")
	client := registrationTestNew(t, fixture.endpoint, options)
	ctx := &registrationReentrantContext{Context: t.Context(), client: client}
	send, results := registrationTestCompletion(t)
	send.AutoRefresh = true
	out := registrationTestPrepare(t, client, Update)
	if _, err := client.Send(ctx, out, send); err != nil {
		t.Fatal(err)
	}
	request := registrationTestRead(t, fixture)
	registrationTestReply(t, fixture, request, 200, "OK", "Contact: <sip:device@example.test>;expires=28\r\n")
	result := endpointAwait(t, results)
	if result.result.Err != nil || !result.state.RefreshScheduled || ctx.calls.Load() == 0 || ctx.blocked.Load() {
		t.Fatalf("refresh state = %+v, error %v, caller-context calls %d, blocked %t",
			result.state, result.result.Err, ctx.calls.Load(), ctx.blocked.Load())
	}
}
