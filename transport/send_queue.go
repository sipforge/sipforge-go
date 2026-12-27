package transport

import (
	"cmp"
	"slices"
)

// SendQueue owns queued sends and the active write lane of one stream.
// The zero value is empty. The caller serializes access with stream state
// transitions and supplies nonzero values for admitted operations.
type SendQueue[T comparable] struct {
	pending []T
	writing bool
}

// Len reports the number of queued sends. It excludes the active write.
func (q *SendQueue[T]) Len() int { return len(q.pending) }

// Writing reports whether a send owns the write lane.
func (q *SendQueue[T]) Writing() bool { return q.writing }

// Admit assigns the write lane to item if inline delivery is allowed and the
// stream has no active or queued send. Otherwise it appends item to the queue.
// An inline send keeps the lane until FinishWrite.
func (q *SendQueue[T]) Admit(item T, allowInline bool) (inline bool) {
	if allowInline && !q.writing && len(q.pending) == 0 {
		q.writing = true
		return true
	}
	q.pending = append(q.pending, item)
	return false
}

// Cancel removes item if it is still queued.
func (q *SendQueue[T]) Cancel(item T) bool {
	i := slices.Index(q.pending, item)
	if i < 0 {
		return false
	}
	q.pending = slices.Delete(q.pending, i, i+1)
	return true
}

// Claim takes the next send when the stream can write or drain. A writable
// claim takes the lane until FinishWrite. A terminal claim returns the stream
// cause with the operation and leaves the lane idle. A zero operation with
// wait false signals that the drain is complete. When wait is true, the caller
// waits for a serialized state change before trying again.
func (q *SendQueue[T]) Claim(phase StreamState, ready, terminalReady, closing bool, cause error) (op T, err error, wait bool) {
	var zero T
	switch {
	case phase == StreamDisconnected && terminalReady && !q.writing:
		if len(q.pending) == 0 {
			return zero, nil, false
		}
		err = cmp.Or(cause, ErrUnavailable)
	case phase == StreamConnected && ready && !closing && !q.writing && len(q.pending) != 0:
		q.writing = true
	default:
		return zero, nil, true
	}
	op = q.pending[0]
	q.pending[0] = zero
	q.pending = q.pending[1:]
	return op, err, false
}

// FinishWrite releases the lane after a claimed write.
func (q *SendQueue[T]) FinishWrite() { q.writing = false }
