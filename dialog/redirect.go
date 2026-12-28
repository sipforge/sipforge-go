package dialog

import (
	"errors"
	"io"
	"math"
	"strings"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// RedirectInviteRouting holds the expected draft and wire routing fields of
// an INVITE that has already gone through route selection.
type RedirectInviteRouting struct {
	draft, wire RequestEnvelope
}

// SnapshotRedirectInviteRouting snapshots the selected route. The wire
// projection also captures typed URI and visibility changes.
func SnapshotRedirectInviteRouting(message *sip.Message) (RedirectInviteRouting, error) {
	before, err := SnapshotRequestEnvelope(message)
	if err != nil {
		return RedirectInviteRouting{}, err
	}
	projected, err := message.RequestRoutingWire()
	if err != nil {
		return RedirectInviteRouting{}, errors.Join(routing.ErrInvalidRoute, err)
	}
	expected, err := sip.Parse(projected)
	if err != nil {
		return RedirectInviteRouting{}, errors.Join(routing.ErrInvalidRoute, err)
	}
	wireEnvelope, err := SnapshotRequestEnvelope(expected)
	if err != nil {
		return RedirectInviteRouting{}, err
	}
	return RedirectInviteRouting{draft: before, wire: wireEnvelope}, nil
}

// Validate checks a replacement INVITE after the transmit hooks have run.
func (snapshot RedirectInviteRouting) Validate(message *sip.Message) error {
	return snapshot.draft.Validate(message, "")
}

// ValidateWire checks the serialized replacement INVITE before admission.
func (snapshot RedirectInviteRouting) ValidateWire(wire []byte) error {
	encoded, err := sip.Parse(wire)
	if err != nil {
		return errors.Join(transaction.ErrInvalid, err)
	}
	return snapshot.wire.Validate(encoded, "")
}

// ReplacementInviteSource holds an initial INVITE and its original branch
// identity. Its source message must remain stable through projection and
// field copying.
type ReplacementInviteSource struct {
	original *sip.Message
	key      Key
	to       sip.Header
	cseq     uint32
}

// NewReplacementInviteSource identifies the original client INVITE. A To
// tag is not permitted because redirects and interval retries start a new
// branch attempt.
func NewReplacementInviteSource(original *sip.Message) (ReplacementInviteSource, error) {
	if !original.IsRequest() || original.Method().Kind() != sip.MethodInvite {
		return ReplacementInviteSource{}, ErrInvalid
	}
	key, to, sequence, err := InviteIdentity(original)
	if err != nil {
		return ReplacementInviteSource{}, errors.Join(ErrInvalid, err)
	}
	if key.RemoteTag != "" {
		return ReplacementInviteSource{}, ErrInvalid
	}
	return ReplacementInviteSource{original: original, key: key, to: to, cseq: sequence}, nil
}

// NextCSeq verifies that the current branch can prepare a replacement for
// this initial INVITE and assigns its next sequence.
func (source ReplacementInviteSource) NextCSeq(current Info, initialCSeq uint32) (uint32, error) {
	if current.Role != transaction.ClientRole || (current.State != Initial && current.State != Early && current.State != Terminated) {
		return 0, ErrState
	}
	if source.key.CallID != current.Key.CallID || source.key.LocalTag != current.Key.LocalTag ||
		source.cseq == 0 || source.cseq > initialCSeq || initialCSeq >= math.MaxInt32 {
		return 0, ErrInvalid
	}
	return initialCSeq + 1, nil
}

// Project validates the target and parties for a replacement branch. A
// redirect can replace the called identity. An interval retry keeps the
// original target and uses a fresh local tag. The result owns its target;
// clone borrowed party and Contact rows before retaining the branch.
func (source ReplacementInviteSource) Project(target *sip.URI, replaceTo, retryInterval bool) (Info, error) {
	original := source.original
	if original == nil {
		return Info{}, ErrInvalid
	}
	var err error
	if retryInterval {
		target, err = ClientTarget(original.RequestURI(), nil, nil)
	} else {
		target, err = prepareRedirectTarget(target, original.RequestURI().Scheme() == "sips")
	}
	if err != nil {
		return Info{}, err
	}
	to := source.to
	if replaceTo {
		to, err = redirectToHeader(target)
		if err != nil {
			return Info{}, err
		}
	}
	from, err := transaction.Singleton(original, "From", "f", sip.HeaderFrom)
	if err != nil {
		return Info{}, err
	}
	contact, err := transaction.Singleton(original, "Contact", "m", sip.HeaderContact)
	if err != nil {
		return Info{}, errors.Join(ErrInvalidURI, err)
	}
	key := source.key
	if retryInterval {
		address, _ := from.Address()
		if address == nil {
			return Info{}, ErrInvalidURI
		}
		from, err = UntagClientParty(from, address, address.URI())
		if err != nil {
			return Info{}, err
		}
		tag := requestfields.NewIdentifier()
		from, err = requestfields.AppendAddressTag(from, tag)
		if err != nil {
			return Info{}, err
		}
		key.LocalTag = string(tag)
	}
	for _, row := range [...]sip.Header{from, to, contact} {
		if _, err := AddressURI(row); err != nil {
			return Info{}, err
		}
	}
	return Info{
		Key: key, Role: transaction.ClientRole, State: Initial,
		Local: from, Remote: to, Contact: contact, Target: target,
	}, nil
}

// prepareRedirectTarget validates and owns a redirect candidate. A secure
// source requires a SIPS target. URI headers are rejected and a method
// parameter is omitted from the projected Request-URI.
func prepareRedirectTarget(target *sip.URI, secure bool) (*sip.URI, error) {
	bare, ok := target.AsSIPURI()
	if !ok || (secure && target.Scheme() != "sips") {
		return nil, ErrInvalidURI
	}
	if len(bare.Components().Headers) != 0 {
		return nil, ErrInvalidURI
	}
	if _, method := bare.Parameter("method"); !method {
		return ClientTarget(target, nil, nil)
	}
	// The Request-URI writer drops method and preserves the escaped spelling
	// of the remaining components.
	value, err := redirectURIText(target, sip.SIPURIProtocolRequest)
	if err != nil {
		return nil, err
	}
	target, err = sip.ParseURI(value, sip.URIParseOptions{})
	if err != nil {
		return nil, errors.Join(ErrInvalidURI, err)
	}
	return target, nil
}

func redirectToHeader(target *sip.URI) (sip.Header, error) {
	value, err := redirectURIText(target, sip.SIPURIProtocolFromTo)
	if err != nil {
		return sip.Header{}, err
	}
	nameAddr := make([]byte, 0, len(value)+2)
	nameAddr = append(nameAddr, '<')
	nameAddr = append(nameAddr, value...)
	nameAddr = append(nameAddr, '>')
	return requestfields.Parse([]byte("To"), nameAddr)
}

func redirectURIText(target *sip.URI, field sip.SIPURIProtocolField) ([]byte, error) {
	options := sip.SIPURIWriteOptions{ProtocolField: field}
	for size := 128; ; size *= 2 {
		value := make([]byte, size)
		n, err := target.WriteToBuffer(value, options)
		if err == nil {
			return value[:n], nil
		}
		if !errors.Is(err, io.ErrShortBuffer) || size > math.MaxInt/2 {
			return nil, errors.Join(ErrInvalidURI, err)
		}
	}
}

// CopyFields applies the original INVITE's inherited rows
// and body to a prepared replacement INVITE. The replacement keeps its fresh
// envelope and omits the original credentials. It returns an owned snapshot
// of inherited Route rows. On error, discard the partially edited draft.
func (source ReplacementInviteSource) CopyFields(message *sip.Message) ([]sip.Header, error) {
	original := source.original
	if original == nil {
		return nil, ErrInvalid
	}
	if _, _, ok := original.FindHeaderByName([]byte("Max-Forwards"), nil, 0); ok {
		maxForwards, err := transaction.Singleton(original, "Max-Forwards", "", sip.HeaderMaxForwards)
		if err != nil {
			return nil, err
		}
		index, _, _ := message.FindHeaderByType(sip.HeaderMaxForwards, 0)
		if err := message.ReplaceHeader(index, maxForwards); err != nil {
			return nil, err
		}
	}
	var routes []sip.Header
	for i := range original.HeaderCount() {
		row, _ := original.HeaderAt(i)
		switch strings.ToLower(string(row.Name())) {
		case "via", "v", "from", "f", "to", "t", "call-id", "i", "cseq", "contact", "m", "max-forwards",
			"authorization", "proxy-authorization":
			continue
		case "route":
			routes = append(routes, row.Clone())
		}
		if err := message.AppendHeader(row); err != nil {
			return nil, err
		}
	}
	body, err := original.Body().Clone()
	if err != nil {
		return nil, err
	}
	if err := message.SetBody(body); err != nil {
		return nil, err
	}
	return routes, nil
}
