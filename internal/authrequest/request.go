// Package authrequest connects authentication to caller-owned editable SIP
// messages and to the routing and retry state owned by the sender.
package authrequest

import "github.com/sipforge/sipforge-go/sip"

// Request wraps one editable message and its stale renewal count. Use Bind
// to initialize it. The zero value contains no message. Serialize access to
// a request and its message.
type Request struct {
	message      *sip.Message
	staleUses    *int
	checkRoute   func() error
	restoreRoute func() error
}

// Bind associates an editable message with its owner's renewal state.
// An absent count allocates independent state, and absent route operations
// leave routing entirely to the caller.
func Bind(message *sip.Message, staleUses *int, checkRoute, restoreRoute func() error) *Request {
	if staleUses == nil {
		staleUses = new(int)
	}
	return &Request{
		message:      message,
		staleUses:    staleUses,
		checkRoute:   checkRoute,
		restoreRoute: restoreRoute,
	}
}

// Message returns the borrowed editable message. It is nil for a nil or
// zero request.
func (r *Request) Message() *sip.Message {
	if r == nil {
		return nil
	}
	return r.message
}

// CheckRoute verifies that the transmitted route can be restored.
func CheckRoute(r *Request) error {
	if r.checkRoute == nil {
		return nil
	}
	return r.checkRoute()
}

// RestoreRoute restores the route captured by the sending owner.
func RestoreRoute(r *Request) error {
	if r.restoreRoute == nil {
		return nil
	}
	return r.restoreRoute()
}

// StaleUses returns the number of stale renewals applied to this request.
func StaleUses(r *Request) int {
	return *r.staleUses
}

// RecordStaleUse increments the request's stale renewal count.
func RecordStaleUse(r *Request) {
	(*r.staleUses)++
}
