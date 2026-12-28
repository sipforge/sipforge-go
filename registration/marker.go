package registration

import (
	"bytes"
	"net/url"
	"strings"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
)

const registrationMarkerName = "x-uid"

func registrationContactMarker(uri *sip.URI) string {
	target, ok := uri.AsSIPURI()
	if !ok {
		return ""
	}
	marker, _ := target.Parameter(registrationMarkerName)
	return string(marker)
}

func applyRegistrationContactMarkers(contacts []sip.Header, wireURIs []*sip.URI, previous registrationConfiguration) error {
	if len(contacts) == 0 {
		return nil
	}
	var prior []*sip.URI
	record := func(header sip.Header) error {
		uri, err := registrationWireContactURI(header)
		if err != nil {
			return err
		}
		if target, ok := uri.AsSIPURI(); ok {
			if _, present := target.Parameter(registrationMarkerName); present {
				prior = append(prior, uri)
			}
		}
		return nil
	}
	for _, header := range previous.contacts {
		if err := record(header); err != nil {
			return err
		}
	}
	for _, removal := range previous.removals {
		if err := record(removal.header); err != nil {
			return err
		}
	}

	for i, uri := range wireURIs {
		target, ok := uri.AsSIPURI()
		if !ok {
			continue
		}
		if _, present := target.Parameter(registrationMarkerName); present {
			continue
		}
		parameter, err := retainedRegistrationContactMarker(uri, prior)
		if err != nil {
			return err
		}
		if parameter == nil {
			parameter = append([]byte(";"+registrationMarkerName+"="), requestfields.NewIdentifier()...)
		}
		marked, err := addRegistrationContactMarker(contacts[i], parameter)
		if err != nil {
			return err
		}
		wire, err := registrationWireContactURI(marked)
		if err != nil {
			return err
		}
		contacts[i], wireURIs[i] = marked, wire
	}
	return nil
}

func retainedRegistrationContactMarker(uri *sip.URI, prior []*sip.URI) ([]byte, error) {
	var existing *sip.URI
	for _, candidate := range prior {
		if !candidate.Match(uri, sip.SIPURIMatchOptions{Protocol: true}) {
			continue
		}
		if existing != nil {
			// Several previously configured bindings can differ only in
			// their supplied markers. No particular marker is implied here.
			return nil, nil
		}
		existing = candidate
	}
	if existing == nil {
		return nil, nil
	}
	wire, err := renderRegistrationURI(existing, 64, sip.SIPURIWriteOptions{})
	if err != nil {
		return nil, err
	}
	// Use the original escaped spelling of the marker. Reserved literal
	// and escaped URI bytes do not necessarily compare as equivalent.
	start := registrationURIAddressStart(wire)
	wire, _, _ = bytes.Cut(wire[start:], []byte("?"))
	_, tail, found := bytes.Cut(wire, []byte(";"))
	for found {
		parameter, rest, more := bytes.Cut(tail, []byte(";"))
		name, _, _ := bytes.Cut(parameter, []byte("="))
		decoded, err := url.PathUnescape(string(name))
		if err == nil && strings.EqualFold(decoded, registrationMarkerName) {
			return append([]byte{';'}, parameter...), nil
		}
		tail, found = rest, more
	}
	return nil, nil
}

func addRegistrationContactMarker(header sip.Header, parameter []byte) (sip.Header, error) {
	address, _ := header.Address()
	wire, err := renderRegistrationURI(address.URI(), len(header.Value()), sip.SIPURIWriteOptions{})
	if err != nil {
		return sip.Header{}, err
	}
	start := registrationURIAddressStart(wire)
	suffix := len(wire)
	if query := bytes.IndexByte(wire[start:], '?'); query >= 0 {
		suffix = start + query
	}
	value := make([]byte, 0, len(header.Value())+len(parameter)+4)
	if display := address.DisplayName(); display != nil {
		value = append(value, '"')
		value = append(value, display...)
		value = append(value, '"', ' ')
	}
	value = append(value, '<')
	value = append(value, wire[:suffix]...)
	value = append(value, parameter...)
	value = append(value, wire[suffix:]...)
	value = append(value, '>')
	for _, field := range address.Parameters() {
		value = append(value, ';')
		value = append(value, field.Name...)
		if field.HasValue {
			value = append(value, '=')
			value = append(value, field.Value...)
		}
	}
	return requestfields.Parse(header.WireName(), value)
}

// The parser accepts raw at-signs only as userinfo delimiters. Their decoded
// counterparts can appear elsewhere as percent escapes.
func registrationURIAddressStart(wire []byte) int {
	if at := bytes.IndexByte(wire, '@'); at >= 0 {
		return at + 1
	}
	return bytes.IndexByte(wire, ':') + 1
}

func matchRegistrationContactWithoutPort(left, right *sip.URI) bool {
	a, err := registrationContactWithoutPort(left)
	if err != nil {
		return false
	}
	b, err := registrationContactWithoutPort(right)
	return err == nil && a.Match(b, sip.SIPURIMatchOptions{Protocol: true})
}

func registrationContactWithoutPort(uri *sip.URI) (*sip.URI, error) {
	wire, err := renderRegistrationURI(uri, 64, sip.SIPURIWriteOptions{})
	if err != nil {
		return nil, err
	}
	host := registrationURIAddressStart(wire)
	if wire[host] == '[' {
		host += bytes.IndexByte(wire[host:], ']') + 1
	}
	end := len(wire)
	if suffix := bytes.IndexAny(wire[host:], ";?"); suffix >= 0 {
		end = host + suffix
	}
	port := bytes.IndexByte(wire[host:end], ':')
	if port < 0 {
		return uri, nil
	}
	return sip.ParseURI(append(wire[:host+port], wire[end:]...), sip.URIParseOptions{})
}
