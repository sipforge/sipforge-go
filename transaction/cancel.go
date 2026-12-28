package transaction

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/internal/requestline"
	"github.com/sipforge/sipforge-go/sip"
)

// BuildInviteCancel constructs an owned CANCEL from the original wire INVITE.
func BuildInviteCancel(wire []byte) (*sip.Message, error) {
	sent, err := sip.Parse(wire)
	if err != nil || sent.Method().Kind() != sip.MethodInvite {
		return nil, fmt.Errorf("%w: CANCEL requires a sent INVITE", ErrInvalid)
	}
	_, via, ok := sent.FindHeaderByName([]byte("Via"), []byte("v"), 0)
	if !ok {
		return nil, ErrInvalid
	}
	from, err := Singleton(sent, "From", "f", sip.HeaderFrom)
	if err != nil {
		return nil, err
	}
	to, err := Singleton(sent, "To", "t", sip.HeaderTo)
	if err != nil {
		return nil, err
	}
	callID, err := Singleton(sent, "Call-ID", "i", sip.HeaderCallID)
	if err != nil {
		return nil, err
	}
	sequence, _, err := CSeq(sent, true)
	if err != nil {
		return nil, err
	}
	value := strconv.AppendUint(nil, uint64(sequence), 10)
	cseq, err := requestfields.Parse([]byte("CSeq"), append(value, " CANCEL"...))
	if err != nil {
		return nil, err
	}
	maxForwards, err := requestfields.Parse([]byte("Max-Forwards"), []byte("70"))
	if err != nil {
		return nil, err
	}
	target, err := sent.RequestTargetText()
	if err != nil {
		return nil, err
	}
	method, _ := sip.BorrowMethod([]byte("CANCEL"))
	message, err := requestline.New(method, nil, target)
	if err != nil {
		return nil, err
	}
	for _, row := range [...]sip.Header{via, maxForwards, from, to, callID, cseq} {
		if err := message.AppendHeader(row); err != nil {
			return nil, err
		}
	}
	for i := range sent.HeaderCount() {
		row, _ := sent.HeaderAt(i)
		if bytes.EqualFold(row.WireName(), []byte("Route")) {
			if err := message.AppendHeader(row); err != nil {
				return nil, err
			}
		}
	}
	return message, nil
}

// ValidateCancelContent rejects a CANCEL body and required extensions.
func ValidateCancelContent(message *sip.Message) error {
	if message.Body() != nil {
		return ErrInvalid
	}
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		name := row.WireName()
		if bytes.EqualFold(name, []byte("Require")) || bytes.EqualFold(name, []byte("Proxy-Require")) {
			return ErrInvalid
		}
	}
	return nil
}

// ValidateInviteCancel checks that a prepared CANCEL still matches the
// expected wire-derived CANCEL. The caller keeps both messages live.
func ValidateInviteCancel(message, expected *sip.Message) error {
	if message.Method().Kind() != sip.MethodCancel {
		return ErrInvalid
	}
	if err := ValidateCancelContent(message); err != nil {
		return err
	}
	number, _, err := CSeq(message, false)
	if err != nil {
		return err
	}
	wantNumber, _, _ := CSeq(expected, false)
	target, err := message.RequestTargetText()
	if err != nil {
		return err
	}
	wantTarget, _ := expected.RequestTargetText()
	if number != wantNumber || !bytes.Equal(target, wantTarget) {
		return ErrInvalid
	}
	for _, field := range [...]struct {
		name, alias string
		kind        sip.HeaderType
	}{
		{"Via", "v", sip.HeaderVia}, {"From", "f", sip.HeaderFrom},
		{"To", "t", sip.HeaderTo}, {"Call-ID", "i", sip.HeaderCallID},
	} {
		row, err := Singleton(message, field.name, field.alias, field.kind)
		if err != nil {
			return err
		}
		want, _ := Singleton(expected, field.name, field.alias, field.kind)
		if !bytes.Equal(row.Value(), want.Value()) {
			return ErrInvalid
		}
	}
	if !slices.EqualFunc(cancelRoutes(message), cancelRoutes(expected), bytes.Equal) {
		return ErrInvalid
	}
	return nil
}

func cancelRoutes(message *sip.Message) [][]byte {
	var routes [][]byte
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if bytes.EqualFold(row.WireName(), []byte("Route")) {
			routes = append(routes, row.Value())
		}
	}
	return routes
}
