package registration

import (
	"bytes"
	"fmt"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

type registrationSentBinding struct {
	header  sip.Header
	wireURI *sip.URI
	removal bool
}

// snapshotRegistrationBindings captures the logical Contact rows after
// transmit edits, with identities projected as the registrar will see them.
func snapshotRegistrationBindings(message *sip.Message, marker bool, limit int) ([]registrationSentBinding, error) {
	contacts, err := registrationMessageContacts(message)
	if err != nil || len(contacts) == 0 {
		return nil, err
	}
	// Protocol serialization can omit parameters that the renewal would
	// otherwise retain. Bound the full logical headers before copying them.
	if !chargeRegistrationHeaders(&limit, contacts) {
		return nil, sipforge.ErrEndpointCapacity
	}
	expiry, err := registrationInterval(message, "Expires", sip.HeaderExpires)
	if err != nil {
		return nil, err
	}
	bindings := make([]registrationSentBinding, 0, len(contacts))
	for _, header := range contacts {
		address, ok := header.Address()
		if !ok {
			return nil, ErrInvalidRequest
		}
		if address.Wildcard() {
			continue
		}
		wireURI, err := registrationWireContactURI(header)
		if err != nil {
			return nil, err
		}
		if target, ok := wireURI.AsSIPURI(); marker && ok {
			if _, present := target.Parameter(registrationMarkerName); !present {
				return nil, fmt.Errorf("%w: registration Contact is missing x-uid", ErrInvalidRequest)
			}
		}
		seconds, present := address.Expires()
		if !present {
			seconds, present = expiry.Seconds, expiry.Present
		}
		bindings = append(bindings, registrationSentBinding{
			header: header.Clone(), wireURI: wireURI, removal: present && seconds == 0,
		})
	}
	return bindings, nil
}

func matchRegistrationGrants(result *Result, sent []registrationSentBinding, allowMarker bool) {
	if result.Unregister {
		result.Granted = Expiry{Present: true}
		return
	}
	if len(sent) == 0 || len(result.Contacts) == 0 {
		return
	}
	var markers map[string]int
	if allowMarker {
		markers = make(map[string]int, len(sent))
		for i, binding := range sent {
			if marker := registrationContactMarker(binding.wireURI); marker != "" {
				if _, exists := markers[marker]; exists {
					markers[marker] = -1
				} else {
					markers[marker] = i
				}
			}
		}
	}

	type match struct {
		contact   sip.Header
		ambiguous bool
	}
	matches := make([]match, len(sent))
	for _, header := range result.Contacts {
		address, ok := header.Address()
		if !ok || address.Wildcard() {
			continue
		}
		returned := address.URI()
		markerMatch := -1
		if len(markers) > 0 {
			if i, ok := markers[registrationContactMarker(returned)]; ok && i >= 0 {
				if sent[i].wireURI.Match(returned, sip.SIPURIMatchOptions{Protocol: true}) ||
					matchRegistrationContactWithoutPort(sent[i].wireURI, returned) {
					markerMatch = i
				}
			}
		}
		first := -1
		for i, binding := range sent {
			if i != markerMatch && !binding.wireURI.Match(returned, sip.SIPURIMatchOptions{Protocol: true}) {
				continue
			}
			if first < 0 {
				first = i
			} else {
				matches[first].ambiguous = true
				matches[i].ambiguous = true
			}
		}
		if first < 0 {
			continue
		}
		binding := &matches[first]
		if binding.contact.Type() != sip.HeaderInvalid {
			binding.ambiguous = true
		}
		binding.contact = header
	}

	for i, matched := range matches {
		if matched.ambiguous || matched.contact.Type() == sip.HeaderInvalid || sent[i].removal {
			continue
		}
		address, _ := matched.contact.Address()
		expiry := confirmedRegistrationContactExpiry(address, result.Expires)
		result.Bindings = append(result.Bindings, BindingResult{
			Request: sent[i].header.Clone(), Response: matched.contact.Clone(), Expires: expiry,
		})
		if expiry.Present && expiry.Seconds > 0 && (!result.Granted.Present || expiry.Seconds < result.Granted.Seconds) {
			result.Granted = expiry
		}
	}
}

func confirmedRegistrationContactExpiry(address *sip.AddressHeader, fallback Expiry) Expiry {
	seconds, present := address.Expires()
	if !present {
		return fallback
	}
	// Parsing exposes the first expires parameter and retains all of them.
	// A duplicate leaves the binding visible without confirming a duration.
	seen := false
	for _, parameter := range address.Parameters() {
		if !bytes.EqualFold(parameter.Name, []byte("expires")) {
			continue
		}
		if seen {
			return Expiry{}
		}
		seen = true
	}
	return Expiry{Seconds: seconds, Present: true}
}
