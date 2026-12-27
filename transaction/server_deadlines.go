package transaction

import "time"

// ServerTimerAction identifies the work due at a server timer wake.
type ServerTimerAction uint8

const (
	ServerTimerIdle       ServerTimerAction = iota // No protocol work is due.
	ServerTimerRetire                              // Confirmation or final-response retention ended.
	ServerTimerTimeout                             // An INVITE failure response was not acknowledged.
	ServerTimerRetransmit                          // Repeat the INVITE failure response.
	ServerTimerTrying                              // Send the pending or automatic 100 Trying.
)

// InviteServerDeadlines owns the live timing state of an INVITE server.
// A zero value has no armed deadlines. The caller serializes access with
// transaction transitions and owns timer scheduling and response delivery.
type InviteServerDeadlines struct {
	GDeadline time.Time     // Next failure response repeat on an unreliable transport.
	HDeadline time.Time     // Latest time to acknowledge a failure response.
	IDeadline time.Time     // Confirmed retention on an unreliable transport.
	LDeadline time.Time     // Accepted retention on either transport.
	GInterval time.Duration // Current Timer G retransmission interval.
}

// StartAccepted starts Timer L from the first successful response.
// Call only on entry into Accepted so later responses preserve the deadline.
// The timer profile's T1 must permit 64 times T1 to fit in a time.Duration.
func (d *InviteServerDeadlines) StartAccepted(now time.Time, timers Timers) {
	d.LDeadline = now.Add(64 * timers.T1)
}

// StartCompleted starts Timer H from the failure response, and Timer G on an
// unreliable transport. The timer profile's T1 must permit 64 times T1 to
// fit in a time.Duration.
func (d *InviteServerDeadlines) StartCompleted(now time.Time, timers Timers, unreliable, configured bool) {
	delay := 64 * timers.T1
	if configured {
		delay = timers.TD
	}
	d.HDeadline = now.Add(delay)
	if unreliable {
		d.GInterval = timers.T1
		d.GDeadline = now.Add(d.GInterval)
	}
}

// Confirm stops timers G and H on receipt of the matching ACK. It starts
// Timer I on an unreliable transport. A reliable transaction is eligible
// for immediate retirement.
func (d *InviteServerDeadlines) Confirm(now time.Time, timers Timers, unreliable bool) {
	d.GDeadline, d.HDeadline = time.Time{}, time.Time{}
	if unreliable {
		d.IDeadline = now.Add(timers.T4)
	}
}

// Deadline returns the next pending protocol deadline or zero when none is
// armed. Timer H takes precedence when G and H coincide.
func (d *InviteServerDeadlines) Deadline() time.Time {
	switch {
	case !d.HDeadline.IsZero():
		if !d.GDeadline.IsZero() && d.GDeadline.Before(d.HDeadline) {
			return d.GDeadline
		}
		return d.HDeadline
	case !d.IDeadline.IsZero():
		return d.IDeadline
	default:
		return d.LDeadline
	}
}

// Expiry reports whether the transaction has timed out or its retention has
// ended. It does not advance timers and can be used during message admission.
func (d *InviteServerDeadlines) Expiry(state State, now time.Time) ServerTimerAction {
	switch state {
	case Completed:
		if deadlineReached(now, d.HDeadline) {
			return ServerTimerTimeout
		}
	case Confirmed:
		if deadlineReached(now, d.IDeadline) {
			return ServerTimerRetire
		}
	case Accepted:
		if deadlineReached(now, d.LDeadline) {
			return ServerTimerRetire
		}
	}
	return ServerTimerIdle
}

// OnTimer selects what is due and advances Timer G when it claims a repeat.
// A terminal deadline takes priority over a due retransmission.
func (d *InviteServerDeadlines) OnTimer(state State, now time.Time, t2 time.Duration) ServerTimerAction {
	if action := d.Expiry(state, now); action != ServerTimerIdle {
		return action
	}
	if state != Completed || !deadlineReached(now, d.GDeadline) {
		return ServerTimerIdle
	}
	if d.GInterval >= t2-d.GInterval {
		d.GInterval = t2
	} else {
		d.GInterval *= 2
	}
	d.GDeadline = now.Add(d.GInterval)
	return ServerTimerRetransmit
}

// NonInviteServerDeadlines owns the live timing state of an ordinary server.
// A zero value has no armed deadlines. The caller serializes access with
// transaction transitions and owns timer scheduling and response delivery.
type NonInviteServerDeadlines struct {
	TryingDeadline time.Time // Earliest automatic 100 Trying response.
	JDeadline      time.Time // Completed retention on an unreliable transport.
}

// StartTrying sets the Trying threshold from the initial request arrival.
func (d *NonInviteServerDeadlines) StartTrying(received time.Time, timers Timers) {
	d.TryingDeadline = received.Add(timers.TryingDelay())
}

// StartCompleted starts Timer J from a final response on an unreliable
// transport. A reliable transaction is eligible for immediate retirement.
func (d *NonInviteServerDeadlines) StartCompleted(now time.Time, timers Timers, unreliable bool) {
	if unreliable {
		d.JDeadline = now.Add(timers.TD)
	}
}

// CompletionExpired reports whether Timer J has elapsed. An absent Timer J
// does not expire here. The owner retires reliable transactions immediately.
func (d *NonInviteServerDeadlines) CompletionExpired(now time.Time) bool {
	return deadlineReached(now, d.JDeadline)
}

// OnTimer selects retirement or 100 Trying. A write in progress or already
// queued takes precedence over automatic Trying.
func (d *NonInviteServerDeadlines) OnTimer(state State, now time.Time, busy bool) ServerTimerAction {
	switch state {
	case Completed:
		if d.CompletionExpired(now) {
			return ServerTimerRetire
		}
	case Trying:
		if !busy && deadlineReached(now, d.TryingDeadline) {
			return ServerTimerTrying
		}
	}
	return ServerTimerIdle
}

func deadlineReached(now, deadline time.Time) bool {
	return !deadline.IsZero() && !now.Before(deadline)
}
