package transport

// LoopEvent identifies one or more deferred actions in a local datagram send.
type LoopEvent uint8

const (
	// LoopReceive delivers the reflected message.
	LoopReceive LoopEvent = 1 << iota
	// LoopComplete delivers the send result.
	LoopComplete
)

// LoopLifecycle owns the pending events and running holds of a local datagram
// send. Its owner serializes operations with admission, timer claims, and
// cancellation. Initialize it with NewLoopLifecycle before use.
type LoopLifecycle struct {
	committed     bool
	pending       LoopEvent
	running       int
	inlineReceive bool
	completionDue bool
	cancelCause   error
}

// NewLoopLifecycle starts an uncommitted send with one hold for the submitter.
func NewLoopLifecycle() LoopLifecycle { return LoopLifecycle{running: 1} }

// Commit publishes the delayed actions for an admitted send. Set inlineReceive
// while the submitter is delivering a synchronous receive that must precede
// completion. Set watchCancellation if a cancellation watcher needs a hold.
// Call once after send acceptance.
func (l *LoopLifecycle) Commit(delayed LoopEvent, inlineReceive, watchCancellation bool) {
	l.committed, l.pending, l.inlineReceive = true, delayed, inlineReceive
	if watchCancellation {
		l.running++
	}
}

// Committed reports whether this send reached acceptance.
func (l *LoopLifecycle) Committed() bool { return l.committed }

// Claim acquires the requested pending actions for delivery. A nonnil cause
// records caller cancellation while completion is pending. A shutdown
// cause takes precedence and allows all outstanding actions to be settled.
// A closed caller context without a recorded cause defers to the cancellation
// watcher. An inline receive defers completion until it returns.
//
// A nonzero event mask grants one running hold. Release it with Finish
// after delivery. The returned cause remains opaque.
func (l *LoopLifecycle) Claim(event LoopEvent, cause, shutdown error, contextDone bool) (events LoopEvent, terminalCause error) {
	pending := l.pending
	if cause != nil && pending&LoopComplete != 0 {
		l.cancelCause = cause
	}
	switch {
	case shutdown != nil:
		cause = shutdown
	case pending&LoopComplete == 0:
		cause = nil
	case l.cancelCause != nil:
		cause = l.cancelCause
	case contextDone:
		return 0, nil
	}
	if cause != nil {
		event = pending
	}
	event &= pending
	if event&LoopComplete != 0 && l.inlineReceive {
		l.completionDue = true
		event &^= LoopComplete
	}
	if event == 0 {
		return 0, nil
	}
	l.pending &^= event
	l.running++
	if event&LoopComplete != 0 {
		l.cancelCause = nil
	}
	return event, cause
}

// FinishInlineReceive opens the completion gate. A true result indicates
// that the submitter should offer the ready completion to Claim again.
func (l *LoopLifecycle) FinishInlineReceive() bool {
	l.inlineReceive = false
	return l.completionDue
}

// Finish releases a running hold. It reports whether all holds and pending
// events have finished so the owner can release the backing resources.
func (l *LoopLifecycle) Finish() bool {
	l.running--
	return l.running == 0 && l.pending == 0
}
