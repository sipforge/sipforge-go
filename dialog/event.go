package dialog

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// HasGRUU reports whether the SIP or SIPS URI has a GRUU parameter.
func HasGRUU(uri *sip.URI) bool {
	address, ok := uri.AsSIPURI()
	if !ok {
		return false
	}
	_, found := address.Parameter("gr")
	return found
}

// ValidateSubscriptionResponseHeaders checks that the encoded response retains
// the draft's ordered parties, Contact and Record-Route after SIP wire
// projection. wireSize bounds the scratch used for this check.
func ValidateSubscriptionResponseHeaders(draft, encoded *sip.Message, wireSize int) error {
	projected, err := projectSubscribeResponseHeaders(draft, wireSize)
	if err != nil {
		return errors.Join(transaction.ErrInvalid, err)
	}
	got, want := subscribeResponseDialogHeaders(encoded), subscribeResponseDialogHeaders(projected)
	if len(got) != len(want) {
		return ErrInvalid
	}
	for i, row := range got {
		if row.Type() != want[i].Type() || !bytes.Equal(row.Value(), want[i].Value()) {
			return ErrInvalid
		}
	}
	return nil
}

// Project only the protected rows of the validated draft, using the same
// protocol writer as transport encoding. This applies the From/To, dialog
// Contact and Record-Route URI profiles without calling an application body
// writer again.
func projectSubscribeResponseHeaders(draft *sip.Message, limit int) (*sip.Message, error) {
	projected, err := sip.NewResponse(draft.StatusCode(), draft.ReasonPhrase())
	if err != nil {
		return nil, err
	}
	for _, row := range subscribeResponseDialogHeaders(draft) {
		if err := projected.AppendHeader(row); err != nil {
			return nil, err
		}
	}
	limit = max(0, limit)
	for size := min(256, limit); ; size += min(size, limit-size) {
		buf := make([]byte, size)
		n, err := projected.WriteToBuffer(buf)
		if err == nil {
			return sip.Parse(buf[:n])
		}
		if size == limit || !errors.Is(err, io.ErrShortBuffer) {
			return nil, err
		}
	}
}

func subscribeResponseDialogHeaders(message *sip.Message) []sip.Header {
	var rows []sip.Header
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		switch row.Type() {
		case sip.HeaderFrom, sip.HeaderTo, sip.HeaderContact, sip.HeaderRecordRoute:
			rows = append(rows, row)
		case sip.HeaderGeneric:
			name := row.WireName()
			switch string(bytes.ToLower(name)) {
			case "from", "f", "to", "t", "contact", "m", "record-route":
				rows = append(rows, row)
			}
		}
	}
	return rows
}

// ProjectSubscriberNotify reads the initial nonterminal NOTIFY's branch
// identity, remote party, sequence, Contact and received route set.
func ProjectSubscriberNotify(message *sip.Message) (Info, error) {
	if !message.IsRequest() || string(message.Method().Token()) != "NOTIFY" {
		return Info{}, ErrInvalid
	}
	key, err := KeyFromMessage(message, false)
	if err != nil || !key.Complete() {
		return Info{}, errors.Join(ErrInvalid, err)
	}
	sequence, _, err := transaction.CSeq(message, false)
	if err != nil {
		return Info{}, err
	}
	stateRow, err := transaction.Singleton(message, "Subscription-State", "", sip.HeaderSubscriptionState)
	if err != nil {
		return Info{}, err
	}
	state, ok := stateRow.SubscriptionState()
	if !ok || bytes.EqualFold(state.State, []byte("terminated")) {
		return Info{}, ErrInvalid
	}
	from, err := transaction.Singleton(message, "From", "f", sip.HeaderFrom)
	if err != nil {
		return Info{}, err
	}
	remote, err := requestfields.Parse([]byte("To"), from.Value())
	if err != nil {
		return Info{}, errors.Join(ErrInvalidURI, err)
	}
	if _, err := AddressURI(remote); err != nil {
		return Info{}, err
	}
	_, target, err := RefreshContact(message, true)
	if err != nil {
		return Info{}, errors.Join(ErrInvalidURI, err)
	}
	_, routes, err := RecordRoutes(message)
	if err != nil {
		return Info{}, err
	}
	return Info{
		Key: key, Remote: remote, Target: target, Routes: routes,
		State: Confirmed, RemoteCSeq: sequence, HasRemoteCSeq: true,
	}, nil
}

// ValidateSubscriberTargets checks local and remote SIPS Contact requirements
// for the first NOTIFY, accounting for its Record-Route and the selected basis.
func ValidateSubscriberTargets(basis, notify Info, requestTarget *sip.URI) error {
	hop := notify.Target
	if len(notify.Routes) != 0 {
		first, _ := notify.Routes[0].Address()
		hop = first.URI()
	}
	// RFC 3261 §12.1.1 uses the incoming Contact only when the request
	// has no Record-Route.
	secure := requestTarget.Scheme() == "sips" || hop.Scheme() == "sips"
	local, err := AddressURI(basis.Contact)
	if err != nil {
		return err
	}
	if secure && local.Scheme() != "sips" {
		return fmt.Errorf("%w: initial NOTIFY requires a SIPS local Contact", ErrInvalidURI)
	}
	if notify.Target.Scheme() != "sips" && (secure || basis.RequiresSecureTarget()) {
		return fmt.Errorf("%w: initial NOTIFY requires a SIPS remote Contact", ErrInvalidURI)
	}
	return nil
}

// ProjectNotifierRequest derives the parties, Contact, remote target and
// route set from a matched initial SUBSCRIBE or REFER. The local party is
// the response's To before tag selection. It remains borrowed from local.
func ProjectNotifierRequest(request *sip.Message, local, contact sip.Header, contactText []byte) (Info, []sip.Header, error) {
	localURI, err := AddressURI(local)
	if err != nil {
		return Info{}, nil, err
	}
	remote, err := transaction.Singleton(request, "From", "f", sip.HeaderFrom)
	if err != nil {
		return Info{}, nil, err
	}
	if _, err := AddressURI(remote); err != nil {
		return Info{}, nil, err
	}
	_, target, err := RefreshContact(request, true)
	if err != nil {
		return Info{}, nil, errors.Join(ErrInvalidURI, err)
	}
	method := string(request.Method().Token())
	secureRequest := request.RequestURI().Scheme() == "sips"
	if secureRequest && target.Scheme() != "sips" {
		return Info{}, nil, fmt.Errorf("%w: SIPS %s requires a SIPS remote Contact", ErrInvalidURI, method)
	}
	contact, err = Contact(localURI, contact, contactText)
	if err != nil {
		return Info{}, nil, err
	}
	recordRoute, routes, err := RecordRoutes(request)
	if err != nil {
		return Info{}, nil, err
	}
	hop := target
	if len(routes) != 0 {
		first, _ := routes[0].Address()
		hop = first.URI()
	}
	localTarget, _ := AddressURI(contact)
	if method == "REFER" && !HasGRUU(localTarget) {
		return Info{}, nil, fmt.Errorf("%w: REFER requires a local GRUU Contact", ErrInvalidURI)
	}
	if (secureRequest || hop.Scheme() == "sips") && localTarget.Scheme() != "sips" {
		return Info{}, nil, fmt.Errorf("%w: establishing %s response requires a SIPS Contact", ErrInvalidURI, method)
	}
	return Info{Local: local, Remote: remote.Clone(), Contact: contact, Target: target, Routes: routes}, recordRoute, nil
}
