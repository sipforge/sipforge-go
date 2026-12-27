package endpoint

import (
	"errors"
	"fmt"
)

var (
	// ErrEndpointClosed indicates that the endpoint has stopped admission.
	ErrEndpointClosed = errors.New("SIP endpoint is closed")
	// ErrEndpointCapacity indicates that an endpoint registration limit is full.
	ErrEndpointCapacity = errors.New("SIP endpoint capacity exhausted")
)

// EndpointError identifies an endpoint operation and preserves its cause.
// Module is set for operations involving a named module.
type EndpointError struct {
	Op     string
	Module string
	Err    error
}

// Error reports the endpoint operation and its cause.
func (e *EndpointError) Error() string {
	if e.Module != "" {
		return fmt.Sprintf("%s %q: %v", e.Op, e.Module, e.Err)
	}
	return fmt.Sprintf("%s: %v", e.Op, e.Err)
}

// Unwrap returns the cause of the endpoint operation failure.
func (e *EndpointError) Unwrap() error { return e.Err }

func endpointError(op, module string, cause error) error {
	if cause == nil {
		return nil
	}
	return &EndpointError{Op: op, Module: module, Err: cause}
}
