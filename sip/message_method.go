package sip

import (
	"bytes"
	"errors"
	"slices"
)

// Method is a case-sensitive SIP method token. The zero value is invalid.
type Method struct{ token []byte }

// MethodKind distinguishes the RFC 3261 methods from extension methods.
type MethodKind uint8

const (
	MethodInvalid   MethodKind = iota // Missing method.
	MethodInvite                      // INVITE.
	MethodAck                         // ACK.
	MethodOptions                     // OPTIONS.
	MethodBye                         // BYE.
	MethodCancel                      // CANCEL.
	MethodRegister                    // REGISTER.
	MethodExtension                   // Any other valid token.
)

// NewMethod validates and copies token into independent storage.
func NewMethod(token []byte) (Method, error) {
	method, err := BorrowMethod(token)
	if err != nil {
		return Method{}, err
	}
	return method.Clone(), nil
}

// BorrowMethod validates token. Keep its bytes stable while the result is in use.
func BorrowMethod(token []byte) (Method, error) {
	if !validMessageToken(token) {
		return Method{}, errors.New("invalid SIP method token")
	}
	return Method{token: slices.Clip(token)}, nil
}

// Kind returns the method's exact wire identity.
func (m Method) Kind() MethodKind {
	switch string(m.token) {
	case "":
		return MethodInvalid
	case "INVITE":
		return MethodInvite
	case "ACK":
		return MethodAck
	case "OPTIONS":
		return MethodOptions
	case "BYE":
		return MethodBye
	case "CANCEL":
		return MethodCancel
	case "REGISTER":
		return MethodRegister
	default:
		return MethodExtension
	}
}

// Token returns a read-only view of the wire token.
func (m Method) Token() []byte { return slices.Clip(m.token) }

// Equal compares the wire tokens byte for byte.
func (m Method) Equal(other Method) bool { return bytes.Equal(m.token, other.token) }

// Clone returns an independently owned copy of the token.
func (m Method) Clone() Method { return Method{token: slices.Clip(bytes.Clone(m.token))} }

// NewRequest constructs a request with an owned method and bare Request-URI.
func NewRequest(method Method, target *URI) (*Message, error) {
	if !validMessageToken(method.token) {
		return nil, errors.New("invalid SIP request method")
	}
	if target == nil {
		return nil, errors.New("missing SIP request target")
	}
	if _, err := measureMessageRequestTarget(uriValue(*target)); err != nil {
		return nil, err
	}
	owned := target.Clone()
	m := &Message{}
	m.envelope.start.method = method.Clone().token
	if owned.sip != nil {
		m.envelope.start.sipTarget = sipURI(*owned.sip)
	} else {
		m.envelope.start.otherTarget = uriValue(*owned)
	}
	return m, nil
}

// NewResponse constructs a response with an owned reason phrase. An empty
// reason encodes an empty phrase.
func NewResponse(status int, reason []byte) (*Message, error) {
	if !validMessageStatus(status) {
		return nil, errMessageStatusValue
	}
	if !validMessageReason(reason) {
		return nil, errMessageStartSyntax
	}
	return &Message{envelope: messageEnvelope{start: messageStartLine{
		status: status, reason: slices.Clip(bytes.Clone(reason)),
	}}}, nil
}

// Method returns the request method or an invalid value for a response.
// Its token is borrowed from the message.
func (m *Message) Method() Method {
	if !m.IsRequest() {
		return Method{}
	}
	return Method{token: m.envelope.start.method}
}

// RequestURI returns an independently owned snapshot of the request target.
// It returns nil for a response or invalid message.
func (m *Message) RequestURI() *URI {
	if !m.IsRequest() {
		return nil
	}
	target := m.envelope.start.targetURI()
	return (*URI)(target.clone())
}

// ReasonPhrase returns a read-only view of the response reason or nil for a request.
func (m *Message) ReasonPhrase() []byte {
	if m == nil {
		return nil
	}
	return slices.Clip(m.envelope.start.reason)
}

// ParseStatusLine parses exactly one response status line with an optional
// terminal CRLF. The returned reason borrows src.
func ParseStatusLine(src []byte) (status int, reason []byte, err error) {
	status, reason, err = parseMessageStatusLine(src)
	if err != nil {
		return 0, nil, messageParseFailure{
			section: messageParseStatusLine, invalidValue: errors.Is(err, errMessageStatusValue),
			line: 1, cause: err,
		}.public()
	}
	return status, reason, nil
}

// DefaultReasonPhrase returns the default phrase for a status code.
func DefaultReasonPhrase(status int) string { return defaultMessageReason(status) }
