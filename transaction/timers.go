package transaction

import (
	"errors"
	"math"
	"time"
)

// Timers holds the intervals used by transaction timers. Start with
// DefaultTimers to obtain a complete profile. A zero field in an update
// preserves the current interval.
type Timers struct {
	T1 time.Duration // Initial retransmission interval.
	T2 time.Duration // Maximum retransmission interval for timers with a T2 cap.
	T4 time.Duration // Non-INVITE client completion retention on UDP.
	TD time.Duration // Non-INVITE timeout and UDP server retention, and configured INVITE timeouts.
}

// DefaultTimers returns the default transaction timer profile.
func DefaultTimers() Timers {
	return Timers{T1: 500 * time.Millisecond, T2: 4 * time.Second, T4: 5 * time.Second, TD: 32 * time.Second}
}

// Update returns a validated profile with nonzero update fields applied.
// The resulting intervals must be positive, T1 must be at most T2, and the
// provisional response delay must fit in a time.Duration.
func (current Timers) Update(update Timers) (Timers, error) {
	for _, field := range []struct {
		current *time.Duration
		update  time.Duration
	}{
		{&current.T1, update.T1}, {&current.T2, update.T2},
		{&current.T4, update.T4}, {&current.TD, update.TD},
	} {
		if field.update < 0 {
			return Timers{}, errors.New("negative transaction timer interval")
		}
		if field.update > 0 {
			*field.current = field.update
		}
	}
	if current.T1 <= 0 || current.T2 <= 0 || current.T4 <= 0 || current.TD <= 0 {
		return Timers{}, errors.New("transaction timer intervals must be positive")
	}
	if current.T1 > current.T2 {
		return Timers{}, errors.New("transaction T1 exceeds T2")
	}
	if current.TryingDelay() == 0 {
		return Timers{}, errors.New("transaction provisional response delay overflows")
	}
	return current, nil
}

// TryingDelay returns the nominal time to the first T2 threshold of Timer E.
// It uses only T1 and T2. It returns zero if those intervals are invalid or
// the result overflows a time.Duration.
func (profile Timers) TryingDelay() time.Duration {
	if profile.T1 <= 0 || profile.T1 > profile.T2 {
		return 0
	}
	var elapsed time.Duration
	for interval := profile.T1; ; interval *= 2 {
		if interval > math.MaxInt64-elapsed {
			return 0
		}
		elapsed += interval
		if interval >= profile.T2-interval {
			return elapsed
		}
	}
}
