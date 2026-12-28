package endpoint

import (
	"errors"
	"time"

	"github.com/sipforge/sipforge-go/internal/scheduler"
)

// After schedules one callback on the endpoint's bounded timer scheduler.
// Zero delay is valid, and the callback runs on a scheduler worker. It may
// run before After returns. The returned cancellation function is idempotent,
// is safe to call concurrently, and cancels an unclaimed callback. Claimed
// callbacks may finish after cancellation. Close cancels pending callbacks
// and waits for running callbacks. Return promptly and call Close outside
// callbacks.
func (e *Endpoint) After(delay time.Duration, run func()) (cancel func(), err error) {
	const op = "schedule SIP endpoint callback"
	if e == nil || e.done == nil {
		return nil, endpointError(op, "", ErrEndpointClosed)
	}
	if delay < 0 || run == nil {
		return nil, endpointError(op, "", errors.New("SIP endpoint callback requires a nonnegative delay and a callback"))
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, endpointError(op, "", ErrEndpointClosed)
	}
	timers := e.timers
	entry := new(scheduler.Entry)
	if !timers.Schedule(entry, delay, nil, func(*scheduler.Scheduler, *scheduler.Entry) {
		e.mu.Lock()
		closing := e.closing
		e.mu.Unlock()
		if !closing {
			run()
		}
	}) {
		return nil, endpointError(op, "", ErrEndpointCapacity)
	}
	return func() { timers.Cancel(entry) }, nil
}

// After schedules one callback on the dialog endpoint's bounded timer
// scheduler. Zero delay is allowed. The returned function cancels a callback
// that has not started. An already claimed callback may finish after
// cancellation. Run must return promptly and must not wait for endpoint
// shutdown. The caller can release the dialog handle after scheduling.
func (d *Dialog) After(delay time.Duration, run func()) (cancel func(), err error) {
	const op = "schedule SIP dialog callback"
	if d == nil || d.record == nil || run == nil || delay < 0 {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	r := d.record
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, endpointError(op, "", ErrEndpointClosed)
	}
	if r.Info.State == DialogTerminated {
		return nil, endpointError(op, "", ErrDialogState)
	}
	entry := new(scheduler.Entry)
	if !e.timers.Schedule(entry, delay, nil, func(*scheduler.Scheduler, *scheduler.Entry) { run() }) {
		return nil, endpointError(op, "", ErrEndpointCapacity)
	}
	return func() { e.timers.Cancel(entry) }, nil
}
