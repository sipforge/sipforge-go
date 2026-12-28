package recording

import (
	"bytes"
	"errors"
	"io"
	"math"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/sip"
)

// Role identifies a participant in a recording dialog.
type Role uint8

const (
	SRC Role = iota + 1 // Session Recording Client.
	SRS                 // Session Recording Server.
)

// ErrInvalidInvitation identifies a request or draft that cannot establish
// the selected recording profile.
var ErrInvalidInvitation = errors.New("invalid SIP recording invitation")

// RecognizeInvitation checks the initiating role through Require and Contact
// on an initial INVITE. It is independent of endpoint enablement.
func RecognizeInvitation(message sipforge.MessageView, role Role) bool {
	return role.valid() && siprec.InvitationRole(message) == siprec.Role(role)
}

func addSIPRECRequirement(message *sip.Message) error {
	if siprec.RequiresSIPREC(message) {
		return nil
	}
	row, err := siprec.ParseRoleHeader("Require", []byte("siprec"))
	if err != nil {
		return err
	}
	return message.AppendHeader(row)
}

func (role Role) valid() bool { return role == SRC || role == SRS }

func (role Role) marker() string {
	if role == SRC {
		return "+sip.src"
	}
	return "+sip.srs"
}

// SetContactRole sets the sender's recording feature on a draft with one
// Contact field. A conflicting marker or missing Contact returns an error.
func SetContactRole(message *sip.Message, role Role) error {
	if message == nil {
		return ErrInvalidInvitation
	}
	index, row, ok := siprec.SingleAddressRow(message, "Contact", "m")
	if !ok {
		return ErrInvalidInvitation
	}
	contact, err := markedContact(row, role)
	if err != nil {
		return err
	}
	return message.ReplaceHeader(index, contact)
}

func markedContact(row sip.Header, role Role) (sip.Header, error) {
	row, ok := siprec.TypedAddress(row, "Contact", sip.HeaderContact)
	if !ok || !role.valid() {
		return sip.Header{}, ErrInvalidInvitation
	}
	address, _ := row.Address()
	existing, valid := siprec.ContactRole(address)
	if !valid || existing != 0 && existing != siprec.Role(role) {
		return sip.Header{}, ErrInvalidInvitation
	}
	if existing == siprec.Role(role) {
		return row, nil
	}
	value := bytes.Clone(row.Value())
	value = append(value, ';')
	value = append(value, role.marker()...)
	return siprec.ParseRoleHeader("Contact", value)
}

func localContact(role Role, contact sip.Header, contactText []byte, local sip.Header) (sip.Header, error) {
	if contactText != nil {
		if contact.Type() != sip.HeaderInvalid {
			return sip.Header{}, ErrInvalidInvitation
		}
		row, err := siprec.ParseRoleHeader("Contact", contactText)
		if err != nil {
			return sip.Header{}, err
		}
		contact = row
	}
	if contact.Type() != sip.HeaderInvalid {
		return markedContact(contact, role)
	}
	address, _ := local.Address()
	uri := address.URI()
	if uri.Kind() != sip.URISIP {
		return sip.Header{}, ErrInvalidInvitation
	}
	target := sip.NewNameAddress()
	if err := target.SetNameAddress(nil, uri); err != nil {
		return sip.Header{}, err
	}
	for size := 128; ; size *= 2 {
		buffer := make([]byte, size)
		n, err := target.WriteToBuffer(buffer, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolDialogContact})
		if err == nil {
			value := append(buffer[:n], ';')
			value = append(value, role.marker()...)
			return siprec.ParseRoleHeader("Contact", value)
		}
		if !errors.Is(err, io.ErrShortBuffer) || size > math.MaxInt/2 {
			return sip.Header{}, err
		}
	}
}
