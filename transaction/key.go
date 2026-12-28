// Package transaction owns SIP transaction identity, event ordering, protocol deadlines and derived messages.
package transaction

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

// BranchCookie is the magic cookie used for SIP transaction branches.
const BranchCookie = "z9hG4bK"

// ErrInvalid identifies invalid SIP transaction identity or input.
var ErrInvalid = errors.New("invalid SIP transaction")

// Role identifies the direction of a transaction.
type Role uint8

const (
	ClientRole Role = iota + 1 // The local client originates the request.
	ServerRole                 // The local server received the request.
)

// Key is an owned, comparable SIP transaction identity.
// The zero value identifies no transaction.
type Key struct {
	role                   Role
	branch, method, sentBy string
	port                   uint16
}

// Role returns the role used for matching the key.
func (key Key) Role() Role { return key.role }

// Branch returns the canonical branch spelling used for matching.
func (key Key) Branch() string { return key.branch }

// Method returns the method token used for matching, with case preserved.
func (key Key) Method() string { return key.method }

// SentByHost returns the canonical sent-by host for a server key.
func (key Key) SentByHost() string { return key.sentBy }

// SentByPort returns the effective sent-by port for a server key.
func (key Key) SentByPort() uint16 { return key.port }

// WithMethod returns a key for a related method on the same branch and flow,
// such as CANCEL for an INVITE. The method spelling is preserved.
func (key Key) WithMethod(method string) Key {
	key.method = method
	return key
}

// NewClientKey derives a client lookup key from an already validated branch
// and SIP method.
func NewClientKey(branch string, method sip.Method) Key {
	return Key{role: ClientRole, branch: strings.ToLower(branch), method: string(method.Token())}
}

// WireKey derives a server key for an incoming request and a client key
// for an incoming response. The CSeq method must belong to a transaction.
func WireKey(m *sip.Message) (Key, error) {
	if m == nil || (!m.IsRequest() && m.StatusCode() == 0) {
		return Key{}, fmt.Errorf("%w: expected a SIP message", ErrInvalid)
	}
	_, method, err := CSeq(m, true)
	if err != nil {
		return Key{}, err
	}
	via, err := TopVia(m)
	if err != nil {
		return Key{}, err
	}
	role := ClientRole
	if m.IsRequest() {
		role = ServerRole
	}
	key, _, err := DeriveKey(via, role, method)
	return key, err
}

// InviteServerACKKey derives the server INVITE key and CSeq number from
// a received acknowledgement with an ACK CSeq.
func InviteServerACKKey(m *sip.Message) (Key, uint32, error) {
	header, err := Singleton(m, "CSeq", "", sip.HeaderCSeq)
	if err != nil {
		return Key{}, 0, err
	}
	sequence, method, ok := header.CSeq()
	if !ok || method.Kind() != sip.MethodAck {
		return Key{}, 0, fmt.Errorf("%w: invalid INVITE acknowledgement CSeq", ErrInvalid)
	}
	via, err := TopVia(m)
	if err != nil {
		return Key{}, 0, err
	}
	invite, _ := sip.BorrowMethod([]byte("INVITE"))
	key, _, err := DeriveKey(via, ServerRole, invite)
	return key, sequence, err
}

// DeriveKey makes an independent comparable key and returns the original
// Via branch spelling. Supply the SIP method selected for matching. A server
// key also includes its canonical sent-by host and effective port.
func DeriveKey(via *sip.ViaHeader, role Role, method sip.Method) (Key, string, error) {
	branch, present := via.Branch()
	if !present {
		return Key{}, "", fmt.Errorf("%w: top Via has no branch", ErrInvalid)
	}
	spelling := string(branch)
	key := Key{role: role, branch: strings.ToLower(spelling), method: string(method.Token())}
	switch role {
	case ClientRole:
		return key, spelling, nil
	case ServerRole:
		if !strings.HasPrefix(spelling, BranchCookie) {
			return Key{}, "", fmt.Errorf("%w: server Via branch has no magic cookie", ErrInvalid)
		}
	default:
		return Key{}, "", fmt.Errorf("%w: unknown transaction role", ErrInvalid)
	}
	host := string(via.SentByHost())
	if host == "" {
		return Key{}, "", fmt.Errorf("%w: server Via has no sent-by host", ErrInvalid)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		key.sentBy = ip.Unmap().String()
	} else {
		// SIP parses sent-by names as ASCII hostnames.
		key.sentBy = strings.ToLower(host)
	}
	port, explicit := via.SentByPort()
	if !explicit {
		port = transport.UDP.Info().DefaultPort
		if bytes.EqualFold(via.Transport(), []byte("TLS")) {
			port = transport.TLS.Info().DefaultPort
		}
	}
	key.port = port
	return key, spelling, nil
}

// TopVia reads the first logical Via, allowing a generic or compact row.
// An absent or empty Via returns nil. A typed Via may borrow the message.
func TopVia(m *sip.Message) (*sip.ViaHeader, error) {
	_, header, ok := m.FindHeaderByName([]byte("Via"), []byte("v"), 0)
	if !ok {
		return nil, nil
	}
	if via, ok := header.Via(); ok {
		return via, nil
	}
	value := header.Value()
	if len(bytes.Trim(value, " \t")) == 0 {
		return nil, nil
	}
	// Manually constructed generic Via can carry a grouped list; only the
	// first logical hop supplies transaction identity.
	rows, err := sip.ParseHeaderList(nil, append([]byte("Via: "), value...), sip.HeaderListOptions{StopOnError: true})
	if err != nil {
		return nil, fmt.Errorf("%w: top Via: %w", ErrInvalid, err)
	}
	if len(rows) != 0 {
		if via, ok := rows[0].Via(); ok {
			return via, nil
		}
	}
	return nil, fmt.Errorf("%w: invalid top Via", ErrInvalid)
}

// OrdinaryMethod reports whether method uses a non-INVITE transaction.
// It excludes ACK, which is handled through the INVITE transaction.
func OrdinaryMethod(method sip.Method) bool {
	switch method.Kind() {
	case sip.MethodInvalid, sip.MethodInvite, sip.MethodAck:
		return false
	default:
		return true
	}
}

// CSeq reads an unambiguous transaction sequence and method. It checks
// the request method when message is a request. Set allowInvite to admit
// INVITE in addition to the ordinary transaction methods.
func CSeq(m *sip.Message, allowInvite bool) (uint32, sip.Method, error) {
	header, err := Singleton(m, "CSeq", "", sip.HeaderCSeq)
	if err != nil {
		return 0, sip.Method{}, err
	}
	number, method, ok := header.CSeq()
	supported := OrdinaryMethod(method) || (allowInvite && method.Kind() == sip.MethodInvite)
	if !ok || !supported || (m.IsRequest() && !m.Method().Equal(method)) {
		return 0, sip.Method{}, fmt.Errorf("%w: invalid transaction CSeq method", ErrInvalid)
	}
	return number, method, nil
}

// Singleton reads one unambiguous header with the given name and optional
// compact spelling. An existing typed header may borrow message data. A
// generic row must parse to an entire counted header value.
func Singleton(m *sip.Message, name, alias string, kind sip.HeaderType) (sip.Header, error) {
	index, header, ok := m.FindHeaderByName([]byte(name), []byte(alias), 0)
	if !ok {
		return sip.Header{}, fmt.Errorf("%w: transaction has no %s", ErrInvalid, name)
	}
	if _, _, duplicate := m.FindHeaderByName([]byte(name), []byte(alias), index+1); duplicate {
		return sip.Header{}, fmt.Errorf("%w: repeated transaction %s", ErrInvalid, name)
	}
	if header.Type() == kind {
		return header, nil
	}
	header, err := requestfields.Parse([]byte(name), header.Value())
	if err != nil {
		return sip.Header{}, fmt.Errorf("%w: transaction %s: %w", ErrInvalid, name, err)
	}
	return header, nil
}
