package dialog

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/sipforge/sipforge-go/internal/framing"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// ReplacementStatus returns a SIP rejection for an ineligible Replaces
// match or zero when the caller can consider authorizing the replacement.
func ReplacementStatus(info Info, inviteOrigin, usageEnded, earlyOnly bool) int {
	if !inviteOrigin {
		return 481
	}
	if usageEnded || info.State == Terminated {
		return 603
	}
	switch info.State {
	case Confirmed:
		if earlyOnly {
			return 486
		}
	case Early:
		if info.Role != transaction.ClientRole {
			return 481
		}
	default:
		return 481
	}
	return 0
}

// ReplacesHeader builds the field with the peer's tag orientation for an
// eligible INVITE dialog. The caller authorizes the operation separately.
func ReplacesHeader(info Info, inviteActive, earlyOnly bool) (sip.Header, error) {
	key := info.Key
	if !inviteActive || !key.Complete() || (info.State != Confirmed && (info.State != Early || info.Role != transaction.ServerRole)) {
		return sip.Header{}, ErrState
	}
	return sip.NewReplacesHeader(sip.ReplacesValue{
		CallID: []byte(key.CallID), ToTag: []byte(key.RemoteTag), FromTag: []byte(key.LocalTag), EarlyOnly: earlyOnly,
	})
}

// ReplacesView provides the request line and header rows for field checks.
type ReplacesView interface {
	IsRequest() bool
	Method() sip.Method
	HeaderCount() int
	HeaderAt(index int) (sip.Header, bool)
}

// ReplacesField assesses structural validity independently of dialog
// state. Count both the selected wire frame and parsed rows because SIP
// recovery can discard a malformed row.
func ReplacesField(message ReplacesView, frame []byte) (sip.ReplacesValue, bool, error) {
	var zero sip.ReplacesValue
	var row sip.Header
	count, join := 0, false
	if message == nil {
		return zero, false, nil
	}
	for i := range message.HeaderCount() {
		field, _ := message.HeaderAt(i)
		switch {
		case text.CompareFold(field.WireName(), []byte("Replaces")) == 0:
			row = field
			count++
		case text.CompareFold(field.WireName(), []byte("Join")) == 0:
			join = true
		}
	}
	if len(frame) != 0 {
		wireCount, wireJoin := countReplacesWireFields(frame)
		if wireCount != count {
			return zero, true, errors.New("malformed Replaces field")
		}
		join = join || wireJoin
	}
	if count == 0 {
		return zero, false, nil
	}
	if count != 1 || join || !message.IsRequest() || message.Method().Kind() != sip.MethodInvite {
		return zero, true, errors.New("expected one Replaces field on an INVITE without Join")
	}
	value, err := sip.ParseReplaces(row.Value())
	if err != nil {
		return zero, true, fmt.Errorf("malformed Replaces field: %w", err)
	}
	return value, true, nil
}

func countReplacesWireFields(frame []byte) (count int, join bool) {
	_, rest, _ := bytes.Cut(frame, []byte("\r\n"))
	for len(rest) > 0 && !bytes.HasPrefix(rest, []byte("\r\n")) {
		end, consumed, _ := framing.HeaderExtent(rest, false)
		if consumed == 0 {
			break
		}
		name, _, found := bytes.Cut(rest[:end], []byte(":"))
		name = bytes.TrimRight(name, " \t")
		if !found {
			// With a missing separator, a token followed by horizontal
			// whitespace still identifies a failed physical field.
			if i := bytes.IndexAny(name, " \t"); i >= 0 {
				name = name[:i]
			}
		}
		switch {
		case text.CompareFold(name, []byte("Replaces")) == 0:
			count++
		case text.CompareFold(name, []byte("Join")) == 0:
			join = true
		}
		rest = rest[consumed:]
	}
	return count, join
}
