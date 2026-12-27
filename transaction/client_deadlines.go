package transaction

import (
	"math"
	"time"
)

// ClientTimerAction identifies the work due at a client timer wake.
type ClientTimerAction uint8

const (
	ClientTimerIdle       ClientTimerAction = iota // No protocol work is due.
	ClientTimerRetire                              // Final-response retention ended.
	ClientTimerTimeout                             // The request timed out locally.
	ClientTimerCancel                              // The INVITE cancellation wait ended.
	ClientTimerRetransmit                          // Repeat the original request.
)

// InviteClientDeadlines owns the live timing state of an INVITE client.
// A zero value has no armed deadlines. The caller serializes access with
// transaction transitions and owns timer scheduling and transport delivery.
type InviteClientDeadlines struct {
	RetransmitAt time.Time     // Timer A, active while Calling over an unreliable transport.
	TimeoutAt    time.Time     // Timer B or a caller-set Proceeding deadline.
	CancelAt     time.Time     // Deadline for the INVITE to finish after CANCEL.
	RetainUntil  time.Time     // Timer D for failure or M for success.
	Interval     time.Duration // Current Timer A retransmission interval.
	FailureWait  time.Duration // Timer D interval. Zero on reliable transport.
}

// Start initializes Calling deadlines from an accepted send. The timer
// profile's T1 must permit 64 times T1 to fit in a time.Duration.
func (d *InviteClientDeadlines) Start(now time.Time, timers Timers, unreliable, configured bool) {
	callingWait, failureWait := 64*timers.T1, 32*time.Second
	if configured {
		callingWait, failureWait = timers.TD, timers.TD
	}
	*d = InviteClientDeadlines{TimeoutAt: now.Add(callingWait)}
	if unreliable {
		d.FailureWait = failureWait
		d.Interval = timers.T1
		d.RetransmitAt = now.Add(d.Interval)
	}
}

// ActiveDeadline returns the earliest pending-request deadline, or zero when
// none is pending. The completed-transaction deadline is RetainUntil.
func (d InviteClientDeadlines) ActiveDeadline() time.Time {
	deadline := d.TimeoutAt
	if !d.CancelAt.IsZero() && (deadline.IsZero() || d.CancelAt.Before(deadline)) {
		deadline = d.CancelAt
	}
	if !d.RetransmitAt.IsZero() && (deadline.IsZero() || d.RetransmitAt.Before(deadline)) {
		deadline = d.RetransmitAt
	}
	return deadline
}

// RetentionExpired reports whether the final-response retention deadline has
// passed. An absent retention deadline never expires.
func (d InviteClientDeadlines) RetentionExpired(now time.Time) bool {
	return !d.RetainUntil.IsZero() && !now.Before(d.RetainUntil)
}

// OnTimer selects what is due and advances Timer A when it claims a
// retransmission. An earlier timeout wins over cancellation, and cancellation
// wins when the two deadlines coincide.
func (d *InviteClientDeadlines) OnTimer(state State, now time.Time) ClientTimerAction {
	switch state {
	case Completed, Accepted:
		if d.RetentionExpired(now) {
			return ClientTimerRetire
		}
	case Calling, Proceeding:
		if !d.CancelAt.IsZero() && !now.Before(d.CancelAt) &&
			(d.TimeoutAt.IsZero() || !d.TimeoutAt.Before(d.CancelAt)) {
			return ClientTimerCancel
		}
		if !d.TimeoutAt.IsZero() && !now.Before(d.TimeoutAt) {
			return ClientTimerTimeout
		}
		if state == Calling && !d.RetransmitAt.IsZero() && !now.Before(d.RetransmitAt) {
			d.Interval = min(d.Interval, math.MaxInt64/2) * 2
			d.RetransmitAt = now.Add(d.Interval)
			return ClientTimerRetransmit
		}
	}
	return ClientTimerIdle
}

// NonInviteClientDeadlines owns the live timing state of an ordinary client.
// A zero value is unstarted. The caller serializes access with transaction
// transitions and owns timer scheduling and transport delivery.
type NonInviteClientDeadlines struct {
	RetransmitAt       time.Time     // Timer E for unreliable transports.
	TimeoutAt          time.Time     // Timer F, unchanged by provisional responses.
	CompleteAt         time.Time     // Timer K for unreliable transports.
	Interval           time.Duration // Current Timer E retransmission interval.
	Retransmissions    int           // Successful retransmissions already sent.
	MaxRetransmissions int           // Maximum repeats. Zero permits repeats until F.
}

// Start initializes client deadlines from an accepted initial send.
func (d *NonInviteClientDeadlines) Start(now time.Time, timers Timers, unreliable bool, maxRetransmissions int) {
	*d = NonInviteClientDeadlines{TimeoutAt: now.Add(timers.TD), MaxRetransmissions: maxRetransmissions}
	if unreliable {
		d.Interval = timers.T1
		d.RetransmitAt = now.Add(d.Interval)
	}
}

// ActiveDeadline returns the earlier of timers E and F. Timer K is tracked
// separately in CompleteAt once the transaction has a final response.
func (d NonInviteClientDeadlines) ActiveDeadline() time.Time {
	if !d.RetransmitAt.IsZero() && d.RetransmitAt.Before(d.TimeoutAt) {
		return d.RetransmitAt
	}
	return d.TimeoutAt
}

// OnTimer selects retirement, local timeout or retransmission. Timer F has
// priority over Timer E. An exhausted repeat budget also times out upon the
// next Timer E expiry.
func (d NonInviteClientDeadlines) OnTimer(state State, now time.Time) ClientTimerAction {
	switch state {
	case Completed:
		if !d.CompleteAt.IsZero() && !now.Before(d.CompleteAt) {
			return ClientTimerRetire
		}
	case Calling, Proceeding:
		if !now.Before(d.TimeoutAt) {
			return ClientTimerTimeout
		}
		if !d.RetransmitAt.IsZero() && !now.Before(d.RetransmitAt) {
			if d.MaxRetransmissions != 0 && d.Retransmissions >= d.MaxRetransmissions {
				return ClientTimerTimeout
			}
			return ClientTimerRetransmit
		}
	}
	return ClientTimerIdle
}

// MarkRetransmitted records a successful Timer E send and advances its
// next deadline. In Proceeding the next interval is T2. In Calling the
// interval doubles up to T2.
func (d *NonInviteClientDeadlines) MarkRetransmitted(state State, now time.Time, t2 time.Duration) {
	if d.Retransmissions < math.MaxInt {
		d.Retransmissions++
	}
	if state == Proceeding || d.Interval >= t2-d.Interval {
		d.Interval = t2
	} else {
		d.Interval *= 2
	}
	d.RetransmitAt = now.Add(d.Interval)
}
