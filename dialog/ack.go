package dialog

import (
	"bytes"
	"errors"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// RequestEnvelope owns the request target, parties and ordered Route fields
// used to validate an already prepared dialog request.
type RequestEnvelope struct {
	target, from, to string
	routes           []string
}

// SnapshotRequestEnvelope captures the routing fields and parties without
// retaining a reference to message.
func SnapshotRequestEnvelope(message *sip.Message) (RequestEnvelope, error) {
	var snapshot RequestEnvelope
	target, err := message.RequestTargetText()
	if err != nil {
		return snapshot, err
	}
	from, err := transaction.Singleton(message, "From", "f", sip.HeaderFrom)
	if err != nil {
		return snapshot, err
	}
	to, err := transaction.Singleton(message, "To", "t", sip.HeaderTo)
	if err != nil {
		return snapshot, err
	}
	snapshot.target, snapshot.from, snapshot.to = string(target), string(from.Value()), string(to.Value())
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if bytes.EqualFold(row.WireName(), []byte("Route")) {
			snapshot.routes = append(snapshot.routes, string(row.Value()))
		}
	}
	return snapshot, nil
}

// Validate checks that message preserves the original parties and route
// set, and accepts an alternate serialization of the target when supplied.
func (want RequestEnvelope) Validate(message *sip.Message, alternateTarget string) error {
	target, err := message.RequestTargetText()
	if err != nil {
		return errors.Join(ErrInvalid, err)
	}
	if string(target) != want.target && (alternateTarget == "" || string(target) != alternateTarget) {
		return routing.ErrRouteChanged
	}
	from, err := transaction.Singleton(message, "From", "f", sip.HeaderFrom)
	if err != nil {
		return errors.Join(ErrInvalid, err)
	}
	to, err := transaction.Singleton(message, "To", "t", sip.HeaderTo)
	if err != nil {
		return errors.Join(ErrInvalid, err)
	}
	if string(from.Value()) != want.from || string(to.Value()) != want.to {
		return ErrInvalid
	}
	routes := want.routes
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.WireName(), []byte("Route")) {
			continue
		}
		if len(routes) == 0 || string(row.Value()) != routes[0] {
			return routing.ErrRouteChanged
		}
		routes = routes[1:]
	}
	if len(routes) != 0 {
		return routing.ErrRouteChanged
	}
	return nil
}

// SuccessACKIdentity owns the INVITE sequence and credential rows to
// preserve in a direct ACK for a successful response.
type SuccessACKIdentity struct {
	sequence    uint32
	credentials []sip.Header
}

// PrepareSuccessACKIdentity appends the INVITE authorization rows to draft
// in wire order and snapshots those rows for later validation. Keep both
// messages valid for the call. Discard draft if preparation reports an error.
func PrepareSuccessACKIdentity(draft, invite *sip.Message, sequence uint32) (SuccessACKIdentity, error) {
	ack := SuccessACKIdentity{sequence: sequence}
	for i := range invite.HeaderCount() {
		row, _ := invite.HeaderAt(i)
		if !isDialogACKCredential(row) {
			continue
		}
		if err := draft.AppendHeader(row); err != nil {
			return SuccessACKIdentity{}, err
		}
		ack.credentials = append(ack.credentials, row.Clone())
	}
	return ack, nil
}

// Validate checks an ACK against the selected dialog, sequence, Via branch
// and original credentials.
func (ack SuccessACKIdentity) Validate(message *sip.Message, key Key, branch string) error {
	if !message.IsRequest() || message.Method().Kind() != sip.MethodAck {
		return transaction.ErrInvalid
	}
	if err := CheckOutgoingKey(message, key, false); err != nil {
		return err
	}
	cseq, err := transaction.Singleton(message, "CSeq", "", sip.HeaderCSeq)
	if err != nil {
		return err
	}
	sequence, method, ok := cseq.CSeq()
	if !ok || method.Kind() != sip.MethodAck || sequence != ack.sequence {
		return transaction.ErrInvalid
	}
	via, err := transaction.TopVia(message)
	if err != nil {
		return err
	}
	actualBranch, _ := via.Branch()
	if string(actualBranch) != branch {
		return transaction.ErrInvalid
	}
	credentials := ack.credentials
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !isDialogACKCredential(row) {
			continue
		}
		if len(credentials) == 0 || !bytes.EqualFold(row.WireName(), credentials[0].WireName()) ||
			!bytes.Equal(row.Value(), credentials[0].Value()) {
			return transaction.ErrInvalid
		}
		credentials = credentials[1:]
	}
	if len(credentials) != 0 {
		return transaction.ErrInvalid
	}
	return nil
}

func isDialogACKCredential(row sip.Header) bool {
	name := row.WireName()
	return bytes.EqualFold(name, []byte("Authorization")) || bytes.EqualFold(name, []byte("Proxy-Authorization"))
}
