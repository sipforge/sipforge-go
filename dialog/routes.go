package dialog

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// HeaderRows exposes the ordered SIP headers used to derive a route set.
// Keep borrowed row storage stable for the duration of a call.
type HeaderRows interface {
	HeaderCount() int
	HeaderAt(index int) (sip.Header, bool)
}

// AddressURI borrows the underlying SIP or SIPS URI from an address header.
// It returns ErrInvalidURI if the header has no SIP or SIPS address.
func AddressURI(header sip.Header) (*sip.URI, error) {
	address, _ := header.Address()
	uri := address.URI()
	if uri.Kind() != sip.URISIP {
		return nil, ErrInvalidURI
	}
	return uri, nil
}

// RecordRoutes preserves the original rows and builds an equivalent
// Route list. Both results own their data, in received wire order.
// It returns ErrInvalidURI if message is nil.
func RecordRoutes(message HeaderRows) (recordRoute, routes []sip.Header, err error) {
	if message == nil {
		return nil, nil, ErrInvalidURI
	}
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.Name(), []byte("Record-Route")) {
			continue
		}
		if row.Type() != sip.HeaderRecordRoute {
			row, err = requestfields.Parse([]byte("Record-Route"), row.Value())
			if err != nil {
				return nil, nil, fmt.Errorf("%w: %w", ErrInvalidURI, err)
			}
		}
		if _, err := AddressURI(row); err != nil {
			return nil, nil, err
		}
		owned := row.Clone()
		route, err := requestfields.Parse([]byte("Route"), owned.Value())
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrInvalidURI, err)
		}
		recordRoute = append(recordRoute, owned)
		routes = append(routes, route)
	}
	return recordRoute, routes, nil
}

// ClientRouteSet borrows the remote target from the response's Contact and
// returns owned Route rows in reverse Record-Route order. Keep the response
// storage live while using the target, or clone the target to retain it.
func ClientRouteSet(message *sip.Message) (*sip.URI, []sip.Header, error) {
	contact, err := transaction.Singleton(message, "Contact", "m", sip.HeaderContact)
	if err != nil {
		return nil, nil, errors.Join(ErrInvalidURI, err)
	}
	target, err := AddressURI(contact)
	if err != nil {
		return nil, nil, err
	}
	_, routes, err := RecordRoutes(message)
	if err != nil {
		return nil, nil, err
	}
	slices.Reverse(routes)
	return target, routes, nil
}

// RequiresSecureTarget reports whether the target or first route uses SIPS.
func (info Info) RequiresSecureTarget() bool {
	if info.Target.Scheme() == "sips" {
		return true
	}
	if len(info.Routes) != 0 {
		route, _ := info.Routes[0].Address()
		return route.URI().Scheme() == "sips"
	}
	return false
}

// MatchesRecordRoutes checks that the message has the expected ordered
// Record-Route values.
func MatchesRecordRoutes(message HeaderRows, expected []sip.Header) bool {
	index := 0
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.Name(), []byte("Record-Route")) {
			continue
		}
		if index == len(expected) || !bytes.Equal(row.Value(), expected[index].Value()) {
			return false
		}
		index++
	}
	return index == len(expected)
}
