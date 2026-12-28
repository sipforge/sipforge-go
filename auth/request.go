// Package auth provides Digest, AKA and Bearer authentication for SIP
// messages. Applications own credential lookup, authorization decisions and
// request submission.
package auth

import (
	"errors"

	"github.com/sipforge/sipforge-go/internal/authrequest"
	"github.com/sipforge/sipforge-go/sip"
)

// ErrInvalidRequest indicates that the operation requires an editable SIP
// request of an applicable method.
var ErrInvalidRequest = errors.New("invalid request for SIP authentication")

// Request binds an editable SIP message to the authentication state for its
// send attempt. Keep the same binding when processing retries for the
// request. The zero value contains no message.
type Request = authrequest.Request

// NewRequest binds a caller-owned editable SIP request. It borrows message,
// which must remain live and be accessed serially with authentication
// operations. The caller owns request routing and resubmission. For an
// authenticated retry, preserve Call-ID, increment CSeq and supply a fresh
// Via branch before sending.
func NewRequest(message *sip.Message) *Request {
	return authrequest.Bind(message, nil, nil, nil)
}

// MessageView is the read-only view of a SIP message used for authentication.
// Copying the interface does not extend the underlying message's lifetime.
type MessageView interface {
	// IsRequest reports whether the start line describes a request.
	IsRequest() bool
	// StatusCode returns the response status or zero for a request.
	StatusCode() int
	// Method returns the request method or an invalid value for a response.
	Method() sip.Method
	// HeaderCount returns the number of ordered header rows.
	HeaderCount() int
	// HeaderAt borrows the header at a zero-based index.
	HeaderAt(index int) (sip.Header, bool)
	// Clone copies the message into independent, editable storage.
	Clone() (*sip.Message, error)
}

var _ MessageView = (*sip.Message)(nil)
