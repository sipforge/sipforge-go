package transaction

import (
	"bytes"
	"fmt"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/internal/requestline"
	"github.com/sipforge/sipforge-go/sip"
)

// ResponseView exposes the start line and ordered headers of a response.
// HeaderAt uses a zero-based index. Its borrowed rows must stay valid for
// the duration of BuildInviteFailureACK.
type ResponseView interface {
	IsRequest() bool
	StatusCode() int
	HeaderCount() int
	HeaderAt(index int) (sip.Header, bool)
}

// BuildInviteFailureACK constructs an owned ACK for a matching 300–699
// response to a sent INVITE. Supply the INVITE as transmitted and keep both
// inputs live for the call.
func BuildInviteFailureACK(sent *sip.Message, failure ResponseView) (*sip.Message, error) {
	if !sent.IsRequest() || sent.Method().Kind() != sip.MethodInvite {
		return nil, fmt.Errorf("%w: failure ACK requires a sent INVITE", ErrInvalid)
	}
	_, via, ok := sent.FindHeaderByName([]byte("Via"), []byte("v"), 0)
	if !ok {
		return nil, fmt.Errorf("%w: sent INVITE has no Via", ErrInvalid)
	}
	via, err := inviteACKFirstVia(via)
	if err != nil {
		return nil, err
	}
	sentVia, _ := via.Via()
	branch, ok := sentVia.Branch()
	if !ok {
		return nil, fmt.Errorf("%w: sent INVITE Via has no branch", ErrInvalid)
	}
	to, err := inviteACKFailureTo(failure, branch)
	if err != nil {
		return nil, err
	}
	from, err := Singleton(sent, "From", "f", sip.HeaderFrom)
	if err != nil {
		return nil, err
	}
	callID, err := Singleton(sent, "Call-ID", "i", sip.HeaderCallID)
	if err != nil {
		return nil, err
	}
	cseq, err := Singleton(sent, "CSeq", "", sip.HeaderCSeq)
	if err != nil {
		return nil, err
	}
	sequence, method, ok := cseq.CSeq()
	if !ok || method.Kind() != sip.MethodInvite {
		return nil, fmt.Errorf("%w: sent INVITE CSeq method is invalid", ErrInvalid)
	}
	ackSequence := strconv.AppendUint(nil, uint64(sequence), 10)
	ackSequence = append(ackSequence, " ACK"...)
	cseq, err = requestfields.Parse(cseq.WireName(), ackSequence)
	if err != nil {
		return nil, err
	}
	maxForwards, err := inviteACKMaxForwards(sent)
	if err != nil {
		return nil, err
	}
	target, err := sent.RequestTargetText()
	if err != nil {
		return nil, err
	}
	ack, _ := sip.BorrowMethod([]byte("ACK"))
	message, err := requestline.New(ack, nil, target)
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
		name := row.WireName()
		if bytes.EqualFold(name, []byte("Route")) ||
			bytes.EqualFold(name, []byte("Authorization")) ||
			bytes.EqualFold(name, []byte("Proxy-Authorization")) {
			if err := message.AppendHeader(row); err != nil {
				return nil, err
			}
		}
	}
	return message, nil
}

func inviteACKMaxForwards(sent *sip.Message) (sip.Header, error) {
	if _, _, ok := sent.FindHeaderByName([]byte("Max-Forwards"), nil, 0); ok {
		return Singleton(sent, "Max-Forwards", "", sip.HeaderMaxForwards)
	}
	return requestfields.Parse([]byte("Max-Forwards"), []byte("70"))
}

func inviteACKFirstVia(row sip.Header) (sip.Header, error) {
	if _, ok := row.Via(); ok {
		return row, nil
	}
	// A constructed generic Via can carry several logical hops on one row.
	list, err := sip.ParseHeaderList(nil, append([]byte("Via: "), row.Value()...), sip.HeaderListOptions{StopOnError: true})
	if err == nil && len(list) != 0 {
		if _, ok := list[0].Via(); ok {
			return list[0], nil
		}
	}
	return sip.Header{}, fmt.Errorf("%w: invalid failure ACK Via", ErrInvalid)
}

func inviteACKFailureTo(failure ResponseView, branch []byte) (sip.Header, error) {
	if failure == nil || failure.IsRequest() || failure.StatusCode() < 300 || failure.StatusCode() > 699 {
		return sip.Header{}, fmt.Errorf("%w: ACK requires a non-success final response", ErrInvalid)
	}
	var to, cseq, via sip.Header
	for i := range failure.HeaderCount() {
		row, _ := failure.HeaderAt(i)
		name := row.Name()
		switch {
		case bytes.EqualFold(name, []byte("Via")), bytes.EqualFold(name, []byte("v")):
			if via.Type() == sip.HeaderInvalid {
				via = row
			}
		case bytes.EqualFold(name, []byte("To")), bytes.EqualFold(name, []byte("t")):
			if to.Type() != sip.HeaderInvalid {
				return sip.Header{}, fmt.Errorf("%w: repeated failure To", ErrInvalid)
			}
			to = row
		case bytes.EqualFold(name, []byte("CSeq")):
			if cseq.Type() != sip.HeaderInvalid {
				return sip.Header{}, fmt.Errorf("%w: repeated failure CSeq", ErrInvalid)
			}
			cseq = row
		}
	}
	if err := matchInviteACKFailure(via, cseq, branch); err != nil {
		return sip.Header{}, err
	}
	to, err := inviteACKTypedRow(to, "To", sip.HeaderTo)
	if err != nil {
		return sip.Header{}, err
	}
	if _, ok := to.Address(); !ok {
		return sip.Header{}, fmt.Errorf("%w: invalid failure To", ErrInvalid)
	}
	return to, nil
}

func matchInviteACKFailure(via, cseq sip.Header, branch []byte) error {
	via, err := inviteACKFirstVia(via)
	if err != nil {
		return err
	}
	hop, _ := via.Via()
	received, present := hop.Branch()
	cseq, err = inviteACKTypedRow(cseq, "CSeq", sip.HeaderCSeq)
	if err != nil {
		return err
	}
	_, method, ok := cseq.CSeq()
	// Response matching uses the top Via branch and CSeq method. The
	// original INVITE provides the ACK's Call-ID and sequence number.
	if !present || !bytes.EqualFold(branch, received) || !ok || method.Kind() != sip.MethodInvite {
		return fmt.Errorf("%w: final response does not match the INVITE transaction", ErrInvalid)
	}
	return nil
}

func inviteACKTypedRow(row sip.Header, name string, kind sip.HeaderType) (sip.Header, error) {
	if row.Type() == kind {
		return row, nil
	}
	if row.Type() == sip.HeaderGeneric {
		parsed, err := requestfields.Parse([]byte(name), row.Value())
		if err == nil && parsed.Type() == kind {
			return parsed, nil
		}
	}
	return sip.Header{}, fmt.Errorf("%w: invalid failure %s", ErrInvalid, name)
}
