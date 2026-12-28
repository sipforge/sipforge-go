// Package registrationbridge defines the endpoint-owned resources used by
// the registration client for admission, scheduling and retained send drafts.
package registrationbridge

import (
	"errors"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

type keyMarker struct{}

// Key is required to obtain the endpoint registration port.
type Key struct{ _ keyMarker }

// ErrInvalidRequest is shared by the client and endpoint draft guards.
var ErrInvalidRequest = errors.New("invalid SIP registration request")

// Draft binds a prepared send to its original registrar and private owner data.
type Draft struct {
	Registrar *sip.URI
	Data      any
}

// Timer is one reusable entry in the endpoint scheduler. Schedule and Cancel
// use the scheduler's existing admission and claim semantics.
type Timer interface {
	Schedule(time.Duration, func()) bool
	Cancel() bool
}
