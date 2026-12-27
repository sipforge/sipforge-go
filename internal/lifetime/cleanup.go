// Package lifetime manages retained references, cleanup and ownership
// diagnostics for endpoint services.
package lifetime

import (
	"errors"
	"slices"
)

// CleanupStack is owned by a serialized construction and teardown path.
// Its zero value is open and ready to accept callbacks.
type CleanupStack struct {
	callbacks []func() error
	closed    bool
	err       error
}

// Add appends a non-nil callback to an open stack.
func (s *CleanupStack) Add(fn func() error) bool {
	if fn == nil || s.closed {
		return false
	}
	s.callbacks = append(s.callbacks, fn)
	return true
}

// Close runs callbacks once in reverse registration order and joins their errors.
// Repeated calls return the stored result.
func (s *CleanupStack) Close() error {
	if s.closed {
		return s.err
	}
	callbacks := s.callbacks
	s.callbacks = nil
	s.closed = true
	var failures []error
	for _, fn := range slices.Backward(callbacks) {
		if err := fn(); err != nil {
			failures = append(failures, err)
		}
	}
	s.err = errors.Join(failures...)
	return s.err
}

// Rollback closes the stack and returns any cleanup errors joined with cause.
func (s *CleanupStack) Rollback(cause error) error {
	return errors.Join(cause, s.Close())
}
