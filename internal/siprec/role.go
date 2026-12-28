// Package siprec contains recording wire checks shared by the SIPREC and
// native INVITE session layers.
package siprec

import (
	"bytes"
	"errors"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

// Role identifies the sending side of a recording operation.
type Role uint8

const (
	SRC Role = iota + 1
	SRS
)

var ErrInvalidWire = errors.New("invalid SIP recording wire profile")

// Valid reports whether role identifies a recording participant.
func (role Role) Valid() bool { return role == SRC || role == SRS }

// Peer returns the opposing role.
func (role Role) Peer() Role {
	switch role {
	case SRC:
		return SRS
	case SRS:
		return SRC
	default:
		return 0
	}
}

// CheckContact validates the feature tag on Contact. A Contact is required
// for an initial INVITE and a successful response.
func CheckContact(message sipforge.MessageView, role Role, required bool) error {
	if !required {
		found := false
		for i := range message.HeaderCount() {
			row, _ := message.HeaderAt(i)
			name := row.WireName()
			if text.CompareFold(name, []byte("Contact")) == 0 || text.CompareFold(name, []byte("m")) == 0 {
				found = true
				break
			}
		}
		if !found {
			return nil
		}
	}
	_, row, ok := SingleAddressRow(message, "Contact", "m")
	if !ok {
		return ErrInvalidWire
	}
	row, ok = TypedAddress(row, "Contact", sip.HeaderContact)
	if !ok {
		return ErrInvalidWire
	}
	address, _ := row.Address()
	found, valid := ContactRole(address)
	if !valid || found != role {
		return ErrInvalidWire
	}
	return nil
}

func InvitationRole(message sipforge.MessageView) Role {
	if !InitialInvite(message) || !RequiresSIPREC(message) {
		return 0
	}
	_, row, ok := SingleAddressRow(message, "Contact", "m")
	if !ok {
		return 0
	}
	contact, ok := TypedAddress(row, "Contact", sip.HeaderContact)
	if !ok {
		return 0
	}
	address, _ := contact.Address()
	role, valid := ContactRole(address)
	if !valid {
		return 0
	}
	return role
}

func InitialInvite(message sipforge.MessageView) bool {
	if message == nil || !message.IsRequest() || message.Method().Kind() != sip.MethodInvite {
		return false
	}
	_, to, ok := SingleAddressRow(message, "To", "t")
	if !ok {
		return false
	}
	to, ok = TypedAddress(to, "To", sip.HeaderTo)
	if !ok {
		return false
	}
	address, _ := to.Address()
	_, tagged := address.Tag()
	return !tagged
}

func RequiresSIPREC(message sipforge.MessageView) bool {
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if text.CompareFold(row.WireName(), []byte("Require")) != 0 {
			continue
		}
		for tag := range bytes.SplitSeq(row.Value(), []byte(",")) {
			if text.CompareFold(bytes.Trim(tag, " \t"), []byte("siprec")) == 0 {
				return true
			}
		}
	}
	return false
}

func ContactRole(address *sip.AddressHeader) (Role, bool) {
	if address == nil || address.Wildcard() {
		return 0, false
	}
	var role Role
	for _, parameter := range address.Parameters() {
		var found Role
		switch {
		case text.CompareFold(parameter.Name, []byte("+sip.src")) == 0:
			found = SRC
		case text.CompareFold(parameter.Name, []byte("+sip.srs")) == 0:
			found = SRS
		default:
			continue
		}
		if role != 0 || parameter.HasValue {
			return 0, false
		}
		role = found
	}
	return role, true
}

func SingleAddressRow(message sipforge.MessageView, name, compact string) (int, sip.Header, bool) {
	index := -1
	var row sip.Header
	for i := range message.HeaderCount() {
		candidate, _ := message.HeaderAt(i)
		wireName := candidate.WireName()
		if text.CompareFold(wireName, []byte(name)) != 0 && text.CompareFold(wireName, []byte(compact)) != 0 {
			continue
		}
		if index >= 0 {
			return -1, sip.Header{}, false
		}
		index, row = i, candidate
	}
	return index, row, index >= 0
}

func TypedAddress(row sip.Header, name string, kind sip.HeaderType) (sip.Header, bool) {
	if row.Type() == kind {
		return row, true
	}
	if row.Type() == sip.HeaderInvalid {
		return sip.Header{}, false
	}
	var compact string
	switch kind {
	case sip.HeaderFrom:
		compact = "f"
	case sip.HeaderTo:
		compact = "t"
	case sip.HeaderContact:
		compact = "m"
	}
	wireName := row.WireName()
	if text.CompareFold(wireName, []byte(name)) != 0 && text.CompareFold(wireName, []byte(compact)) != 0 {
		return sip.Header{}, false
	}
	parsed, err := ParseRoleHeader(name, row.Value())
	return parsed, err == nil && parsed.Type() == kind
}

func ParseRoleHeader(name string, value []byte) (sip.Header, error) {
	row, consumed, err := sip.ParseHeaderValue([]byte(name), value)
	if err != nil {
		return sip.Header{}, err
	}
	if consumed != len(value) {
		return sip.Header{}, ErrInvalidWire
	}
	return row, nil
}
