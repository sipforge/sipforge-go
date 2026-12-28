// Package transfer implements SIP REFER and its implicit result subscription.
// Applications authorize and perform the action named by Refer-To.
package transfer

import (
	"bytes"
	"errors"
	"io"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/framing"
	"github.com/sipforge/sipforge-go/sip"
)

var errReferTo = errors.New("REFER requires a single valid Refer-To URI")

// ParseReferTo parses one complete Refer-To field value. It returns an
// independently owned resource URI. Field parameters and display names do
// not form part of that URI.
func ParseReferTo(value []byte) (*sip.URI, error) {
	address, err := sip.ParseAddressValue(value)
	if err != nil {
		return nil, errReferTo
	}
	uri := address.URI()
	if uri == nil {
		return nil, errReferTo
	}
	return uri, nil
}

// NewReferToHeader encodes target as an owned Refer-To field in name-address
// form. It preserves any URI parameters or header query.
func NewReferToHeader(target *sip.URI) (sip.Header, error) {
	if target.Kind() == sip.URIInvalid {
		return sip.Header{}, errReferTo
	}
	if target.Kind() != sip.URINameAddress {
		wrapper := sip.NewNameAddress()
		if err := wrapper.SetNameAddress(nil, target); err != nil {
			return sip.Header{}, err
		}
		target = wrapper
	}
	value, err := uriWire(target)
	if err != nil {
		return sip.Header{}, err
	}
	if _, err := ParseReferTo(value); err != nil {
		return sip.Header{}, err
	}
	return sip.NewGenericHeader([]byte("Refer-To"), value)
}

func uriWire(target *sip.URI) ([]byte, error) {
	limit, _, _ := framing.Limits(0, 0)
	for size := 128; ; size = min(size*2, limit) {
		value := make([]byte, size)
		n, err := target.WriteToBuffer(value, sip.SIPURIWriteOptions{})
		if err == nil {
			return value[:n], nil
		}
		if !errors.Is(err, io.ErrShortBuffer) || size == limit {
			return nil, err
		}
	}
}

func targetDialogHeader(key sipforge.DialogKey) (sip.Header, error) {
	if key.CallID == "" || key.LocalTag == "" || key.RemoteTag == "" {
		return sip.Header{}, sipforge.ErrInvalidDialog
	}
	value := []byte(key.CallID + ";local-tag=" + key.RemoteTag + ";remote-tag=" + key.LocalTag)
	if parseTargetDialog(value) != (sipforge.DialogKey{CallID: key.CallID, LocalTag: key.RemoteTag, RemoteTag: key.LocalTag}) {
		return sip.Header{}, sipforge.ErrInvalidDialog
	}
	return sip.NewGenericHeader([]byte("Target-Dialog"), value)
}

func parseTargetDialog(value []byte) sipforge.DialogKey {
	separator := bytes.IndexByte(value, ';')
	if separator < 0 {
		return sipforge.DialogKey{}
	}
	callID := bytes.TrimRight(value[:separator], " \t")
	row, n, err := sip.ParseHeaderValue([]byte("Call-ID"), callID)
	id, valid := row.CallID()
	if err != nil || n != len(callID) || !valid {
		return sipforge.DialogKey{}
	}
	parameters, err := sip.ParseHeaderParameters(value[separator:])
	if err != nil {
		return sipforge.DialogKey{}
	}
	key := sipforge.DialogKey{CallID: string(id)}
	for _, parameter := range parameters {
		var tag *string
		switch {
		case bytes.EqualFold(parameter.Name, []byte("local-tag")):
			tag = &key.LocalTag
		case bytes.EqualFold(parameter.Name, []byte("remote-tag")):
			tag = &key.RemoteTag
		default:
			continue
		}
		if _, err := sip.BorrowMethod(parameter.Value); *tag != "" || !parameter.HasValue || err != nil {
			return sipforge.DialogKey{}
		}
		*tag = string(parameter.Value)
	}
	if key.LocalTag == "" || key.RemoteTag == "" {
		return sipforge.DialogKey{}
	}
	return key
}

func referToName(name []byte) bool {
	return bytes.EqualFold(name, []byte("Refer-To")) || bytes.EqualFold(name, []byte("r"))
}

func targetDialogName(name []byte) bool { return bytes.EqualFold(name, []byte("Target-Dialog")) }

func singletonField(message sipforge.MessageView, match func([]byte) bool) (sip.Header, bool) {
	var result sip.Header
	if message == nil {
		return result, false
	}
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !match(row.WireName()) {
			continue
		}
		if result.Type() != sip.HeaderInvalid {
			return sip.Header{}, false
		}
		result = row
	}
	return result, result.Type() != sip.HeaderInvalid
}

func receivedField(in *sipforge.ReceiveContext, match func([]byte) bool) (sip.Header, bool) {
	row, ok := singletonField(in.Message(), match)
	if !ok || len(in.FrameBytes()) == 0 {
		return row, ok
	}
	// The general SIP parser recovers from malformed header rows. Count their
	// wire names as well so an invalid duplicate cannot follow a valid value.
	_, rest, _ := bytes.Cut(in.FrameBytes(), []byte("\r\n"))
	count := 0
	for len(rest) > 0 && !bytes.HasPrefix(rest, []byte("\r\n")) {
		end, consumed, _ := framing.HeaderExtent(rest, false)
		if consumed == 0 {
			return sip.Header{}, false
		}
		name, _, found := bytes.Cut(rest[:end], []byte(":"))
		if found && match(bytes.TrimRight(name, " \t")) {
			count++
		}
		rest = rest[consumed:]
	}
	return row, count == 1
}
