package dialog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// ClientParty reads a typed or textual dialog party and clears an input tag.
func ClientParty(name string, kind sip.HeaderType, input sip.Header, text []byte) (sip.Header, *sip.URI, error) {
	row, err := requestfields.InputHeader(name, kind, input, text, true, sip.SIPURIProtocolFromTo)
	if err != nil {
		return sip.Header{}, nil, errors.Join(ErrInvalidURI, err)
	}
	uri, err := AddressURI(row)
	if err != nil {
		return sip.Header{}, nil, err
	}
	address, _ := row.Address()
	if _, tagged := address.Tag(); !tagged {
		return row, uri, nil
	}
	untagged, err := UntagClientParty(row, address, uri)
	return untagged, uri, err
}

// UntagClientParty renders an address header without its dialog tag.
func UntagClientParty(row sip.Header, address *sip.AddressHeader, bare *sip.URI) (sip.Header, error) {
	uri := sip.NewNameAddress()
	if err := uri.SetNameAddress(address.DisplayName(), bare); err != nil {
		return sip.Header{}, err
	}
	// Header conversion can add angle brackets and quote a display name.
	// Grow only if canonical rendering needs more room than the input used.
	value := make([]byte, len(row.Value()))
	for {
		n, err := uri.WriteToBuffer(value, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolFromTo})
		if !errors.Is(err, io.ErrShortBuffer) {
			if err != nil {
				return sip.Header{}, err
			}
			value = value[:n]
			break
		}
		if len(value) > math.MaxInt/2 {
			return sip.Header{}, ErrInvalidURI
		}
		value = make([]byte, 2*len(value))
	}
	for _, parameter := range address.Parameters() {
		if bytes.EqualFold(parameter.Name, []byte("tag")) {
			continue
		}
		value = append(value, ';')
		value = append(value, parameter.Name...)
		if parameter.HasValue {
			value = append(value, '=')
			value = append(value, parameter.Value...)
		}
	}
	return requestfields.Parse(row.WireName(), value)
}

// ClientTarget validates and owns a typed or textual SIP target. If neither
// form is supplied it returns fallback.
func ClientTarget(target *sip.URI, text []byte, fallback *sip.URI) (*sip.URI, error) {
	if text != nil {
		if target != nil {
			return nil, fmt.Errorf("%w: supply one target representation", ErrInvalidURI)
		}
		var err error
		target, err = sip.ParseURI(text, sip.URIParseOptions{})
		if err != nil {
			return nil, errors.Join(ErrInvalidURI, err)
		}
	} else if target == nil {
		return fallback, nil
	}
	if _, ok := target.AsSIPURI(); !ok {
		return nil, ErrInvalidURI
	}
	if _, err := target.WriteToBuffer(nil, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRequest}); err != nil && !errors.Is(err, io.ErrShortBuffer) {
		return nil, errors.Join(ErrInvalidURI, err)
	}
	return target.Clone(), nil
}

// Contact validates an explicit dialog Contact or builds one from local.
func Contact(local *sip.URI, header sip.Header, text []byte) (sip.Header, error) {
	if header.Type() != sip.HeaderInvalid || text != nil {
		contact, err := requestfields.InputHeader("Contact", sip.HeaderContact, header, text, false, sip.SIPURIProtocolDialogContact)
		if err != nil {
			return sip.Header{}, fmt.Errorf("%w: %w", ErrInvalidURI, err)
		}
		if _, err := AddressURI(contact); err != nil {
			return sip.Header{}, err
		}
		return contact.Clone(), nil
	}
	options := sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolDialogContact}
	for size := 128; ; size *= 2 {
		wire := make([]byte, size)
		n, err := local.WriteToBuffer(wire[1:size-1], options)
		if err == nil {
			wire[0], wire[n+1] = '<', '>'
			return requestfields.Parse([]byte("Contact"), bytes.Clone(wire[:n+2]))
		}
		if !errors.Is(err, io.ErrShortBuffer) || size > math.MaxInt/2 {
			return sip.Header{}, fmt.Errorf("%w: %w", ErrInvalidURI, err)
		}
	}
}

// RefreshTarget reads an optional dialog Contact and returns its SIP target.
func RefreshTarget(message *sip.Message) (*sip.URI, error) {
	_, target, err := RefreshContact(message, false)
	return target, err
}

// RefreshContact validates the Contact and SIP target for a dialog refresh.
func RefreshContact(message *sip.Message, required bool) (sip.Header, *sip.URI, error) {
	if _, _, ok := message.FindHeaderByName([]byte("Contact"), []byte("m"), 0); !ok && !required {
		return sip.Header{}, nil, nil
	}
	contact, err := transaction.Singleton(message, "Contact", "m", sip.HeaderContact)
	if err != nil {
		return sip.Header{}, nil, err
	}
	if err := requestfields.ValidateAddress(contact, sip.SIPURIProtocolDialogContact); err != nil {
		return sip.Header{}, nil, err
	}
	target, err := AddressURI(contact)
	return contact, target, err
}

// CheckOutgoingKey verifies the outgoing orientation where From is local.
func CheckOutgoingKey(message *sip.Message, want Key, allowUntaggedTo bool) error {
	key, err := KeyFromMessage(message, allowUntaggedTo)
	if err != nil {
		return errors.Join(ErrInvalid, err)
	}
	key.LocalTag, key.RemoteTag = key.RemoteTag, key.LocalTag
	if key != want {
		return ErrInvalid
	}
	return nil
}

// ReliableRefreshSequence returns the sequence of a reliable provisional
// response with one valid RSeq field and Require: 100rel. Zero indicates
// that no reliable sequence can be used.
func ReliableRefreshSequence(message *sip.Message) uint32 {
	if status := message.StatusCode(); status <= 100 || status >= 200 {
		return 0
	}
	found := false
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if row.Type() == sip.HeaderRequire {
			values, _ := row.ListValues()
			for _, value := range values {
				found = found || bytes.EqualFold(value, []byte("100rel"))
			}
		}
	}
	if !found {
		return 0
	}
	index, header, ok := message.FindHeaderByName([]byte("RSeq"), nil, 0)
	if !ok {
		return 0
	}
	if _, _, duplicate := message.FindHeaderByName([]byte("RSeq"), nil, index+1); duplicate {
		return 0
	}
	seq, err := strconv.ParseUint(string(bytes.TrimSpace(header.Value())), 10, 32)
	if err != nil {
		return 0
	}
	return uint32(seq)
}
