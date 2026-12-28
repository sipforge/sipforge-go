// Package forwarding provides SIP request and response forwarding policy.
package forwarding

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// ErrHopLimit indicates an incoming Max-Forwards value of zero.
// Applications can return 483 for a response-bearing request or handle
// an OPTIONS request locally.
var ErrHopLimit = errors.New("SIP request has exhausted Max-Forwards")

// RequestFields contains the parsed identity of an incoming request. Via and
// CallID may borrow the source message. Treat them as read-only.
type RequestFields struct {
	Via      *sip.ViaHeader
	Sequence uint32
	CallID   []byte
	from, to []byte
}

// RequestPlan prepares an outbound forwarding leg. The plan borrows the
// original request and optional replacement URI. Keep both stable until the
// last call to Project or use of Fields.
type RequestPlan struct {
	original   *sip.Message
	target     *sip.URI
	fields     RequestFields
	scheme     string
	hopsIndex  int
	hopsHeader sip.Header
}

// PlanRequest validates the hop limit, incoming identity and any change of
// target scheme before projection. A nil target preserves the Request-URI.
func PlanRequest(original *sip.Message, target *sip.URI) (RequestPlan, error) {
	if !original.IsRequest() {
		return RequestPlan{}, routing.ErrInvalidRoute
	}
	hopsIndex, hopsHeader, err := forwardMaxForwards(original)
	if err != nil {
		return RequestPlan{}, err
	}
	fields, err := ReadRequestFields(original)
	if err != nil {
		return RequestPlan{}, err
	}
	scheme := original.RequestURI().Scheme()
	if target != nil {
		replacementScheme := target.Scheme()
		if (scheme == "sips" && replacementScheme != "sips") ||
			(scheme == "sip" && replacementScheme == "sips") {
			return RequestPlan{}, routing.ErrInvalidRoute
		}
	}
	return RequestPlan{
		original: original, target: target, fields: fields, scheme: scheme,
		hopsIndex: hopsIndex, hopsHeader: hopsHeader,
	}, nil
}

// Fields returns the original parsed identity used to bind a forwarding leg.
func (p RequestPlan) Fields() RequestFields { return p.fields }

// OriginalScheme returns the scheme of the incoming Request-URI.
func (p RequestPlan) OriginalScheme() string { return p.scheme }

// Project creates an editable, independent request with the planned target,
// updated Max-Forwards and a branch-only Via. Complete the new hop before
// encoding the message.
func (p RequestPlan) Project(branch []byte) (*sip.Message, error) {
	if p.original == nil {
		return nil, routing.ErrInvalidRoute
	}
	cloned, err := p.original.Clone()
	if err != nil {
		return nil, err
	}
	if p.target != nil {
		if err := cloned.SetRequestURI(p.target); err != nil {
			return nil, err
		}
	}
	if p.hopsIndex < 0 {
		err = cloned.AppendHeader(p.hopsHeader)
	} else {
		err = cloned.ReplaceHeader(p.hopsIndex, p.hopsHeader)
	}
	if err != nil {
		return nil, err
	}
	if err := cloned.PrependViaBranch(branch); err != nil {
		return nil, err
	}
	return cloned, nil
}

func forwardMaxForwards(request *sip.Message) (int, sip.Header, error) {
	const name = "Max-Forwards"
	index, _, present := request.FindHeaderByName([]byte(name), nil, 0)
	hops := uint64(70)
	if present {
		field, err := transaction.Singleton(request, name, "", sip.HeaderMaxForwards)
		if err != nil {
			return -1, sip.Header{}, err
		}
		number, ok := field.NumericValue()
		if !ok {
			return -1, sip.Header{}, transaction.ErrInvalid
		}
		if number == 0 {
			return -1, sip.Header{}, ErrHopLimit
		}
		hops = number - 1
	}
	var digits [3]byte
	field, err := requestfields.Parse([]byte(name), strconv.AppendUint(digits[:0], hops, 10))
	return index, field, err
}

// ReadRequestFields parses the original Via, sequence, Call-ID and address
// tags required for forwarding. Keep the request stable while using the fields.
func ReadRequestFields(request *sip.Message) (RequestFields, error) {
	if !request.IsRequest() {
		return RequestFields{}, transaction.ErrInvalid
	}
	via, err := transaction.TopVia(request)
	if err != nil {
		return RequestFields{}, err
	}
	if via == nil || len(via.SentByHost()) == 0 || len(via.Transport()) == 0 {
		return RequestFields{}, errors.New("SIP forwarding requires a complete incoming Via")
	}
	cseq, err := transaction.Singleton(request, "CSeq", "", sip.HeaderCSeq)
	if err != nil {
		return RequestFields{}, err
	}
	sequence, method, ok := cseq.CSeq()
	if !ok || !method.Equal(request.Method()) {
		return RequestFields{}, transaction.ErrInvalid
	}
	id, err := transaction.Singleton(request, "Call-ID", "i", sip.HeaderCallID)
	if err != nil {
		return RequestFields{}, err
	}
	callID, _ := id.CallID()
	from, err := forwardAddressTag(request, "From", "f", sip.HeaderFrom)
	if err != nil {
		return RequestFields{}, err
	}
	to, err := forwardAddressTag(request, "To", "t", sip.HeaderTo)
	if err != nil {
		return RequestFields{}, err
	}
	return RequestFields{Via: via, from: from, to: to, CallID: callID, Sequence: sequence}, nil
}

func forwardAddressTag(request *sip.Message, name, alias string, kind sip.HeaderType) ([]byte, error) {
	field, err := transaction.Singleton(request, name, alias, kind)
	if err != nil {
		return nil, err
	}
	address, ok := field.Address()
	if !ok {
		return nil, transaction.ErrInvalid
	}
	tag, _ := address.Tag()
	return tag, nil
}

// DeriveBranch returns an independently owned forwarding branch for the
// request. Supply the owner's stable secret key and fields from the same
// request. Keep the request and its fields stable for the duration of the call.
func DeriveBranch(key []byte, request *sip.Message, fields RequestFields) ([]byte, error) {
	if !request.IsRequest() || fields.Via == nil {
		return nil, transaction.ErrInvalid
	}
	mac := hmac.New(sha256.New, key)
	// Response tags start with a counted, valid Call-ID. The NUL
	// gives this HMAC input a disjoint domain under the same key.
	writeCounted(mac, []byte("\x00sipforge forward branch v1"))
	incoming, _ := fields.Via.Branch()
	if bytes.HasPrefix(incoming, []byte(transaction.BranchCookie)) {
		writeCounted(mac, []byte("cookie"))
		writeCounted(mac, incoming)
	} else {
		target, err := request.RequestTargetText()
		if err != nil {
			return nil, err
		}
		writeCounted(mac, []byte("legacy"))
		writeCounted(mac, fields.to)
		writeCounted(mac, fields.from)
		writeCounted(mac, fields.CallID)
		var sequence [4]byte
		binary.BigEndian.PutUint32(sequence[:], fields.Sequence)
		writeCounted(mac, sequence[:])
		writeCounted(mac, target)
		writeForwardBranchVia(mac, fields.Via)
	}
	var digest [sha256.Size]byte
	return hex.AppendEncode([]byte(transaction.BranchCookie), mac.Sum(digest[:0])), nil
}

func writeForwardBranchVia(mac hash.Hash, via *sip.ViaHeader) {
	writeCounted(mac, bytes.ToUpper(via.Transport()))
	writeCounted(mac, bytes.ToLower(via.SentByHost()))
	port, present := via.SentByPort()
	var portBytes [2]byte
	if present {
		binary.BigEndian.PutUint16(portBytes[:], port)
		writeCounted(mac, portBytes[:])
	} else {
		writeCounted(mac, nil)
	}
	for _, param := range via.Parameters() {
		if bytes.EqualFold(param.Name, []byte("received")) || bytes.EqualFold(param.Name, []byte("rport")) {
			continue
		}
		writeCounted(mac, bytes.ToLower(param.Name))
		valuePresent := byte(0)
		if param.HasValue {
			valuePresent = 1
		}
		_, _ = mac.Write([]byte{valuePresent})
		writeCounted(mac, param.Value)
	}
}

func writeCounted(mac hash.Hash, value []byte) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = mac.Write(length[:])
	_, _ = mac.Write(value)
}

// ValidateBranch verifies that the message still carries the expected top
// Via branch after preparation or transmit hooks.
func ValidateBranch(message *sip.Message, expected string) error {
	via, err := transaction.TopVia(message)
	if err != nil {
		return err
	}
	if via == nil {
		return transaction.ErrInvalid
	}
	branch, present := via.Branch()
	if !present || string(branch) != expected {
		return transaction.ErrInvalid
	}
	return nil
}
