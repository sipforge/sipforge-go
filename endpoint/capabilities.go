package endpoint

import (
	"bytes"
	"errors"

	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

const endpointCapabilityLimit = 32

// AddCapabilities appends individually valid values to one endpoint list.
// It accepts Accept, Allow and Supported and owns the appended values. A
// rejected addition leaves the previous list in place.
func (e *Endpoint) AddCapabilities(kind sip.HeaderType, values ...[]byte) error {
	const op = "add endpoint capabilities"
	index, name := endpointCapabilityIndex(kind)
	if name == "" {
		return endpointError(op, "", errors.New("unsupported capability header type"))
	}
	if e == nil || e.done == nil {
		return endpointError(op, "", ErrEndpointClosed)
	}
	if len(values) > e.limits.CapabilityItems {
		return endpointError(op, "", ErrEndpointCapacity)
	}
	normalized := make([][]byte, len(values))
	for i, value := range values {
		item, err := normalizeEndpointCapability(name, value)
		if err != nil {
			return endpointError(op, "", err)
		}
		normalized[i] = item
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return endpointError(op, "", ErrEndpointClosed)
	}
	if len(normalized) == 0 {
		return nil
	}
	previous, _ := e.capabilities[index].ListValues()
	header, err := appendEndpointCapabilityValues(name, previous, normalized, e.limits.CapabilityItems)
	if err != nil {
		return endpointError(op, "", err)
	}
	e.capabilities[index] = header
	return nil
}

// AddExtensionCapability advertises one Supported option and one Allow
// method atomically. An existing complete option or exact method is kept
// without adding another item. Rejection preserves both lists.
func (e *Endpoint) AddExtensionCapability(option []byte, method sip.Method) error {
	return e.AddExtensionOffer(option, method)
}

// AddExtensionOffer advertises a Supported option, an Allow method and
// Accept media ranges atomically. Existing complete items stay in order.
// Accept values compare exactly so media parameter values preserve case.
// A rejected addition leaves all three lists in place.
func (e *Endpoint) AddExtensionOffer(option []byte, method sip.Method, media ...[]byte) error {
	const op = "add endpoint extension capability"
	if e == nil || e.done == nil {
		return endpointError(op, "", ErrEndpointClosed)
	}
	accept, acceptName := endpointCapabilityIndex(sip.HeaderAccept)
	supported, supportedName := endpointCapabilityIndex(sip.HeaderSupported)
	allow, allowName := endpointCapabilityIndex(sip.HeaderAllow)
	optionItem, err := normalizeEndpointCapability(supportedName, option)
	if err != nil {
		return endpointError(op, "", err)
	}
	methodItem, err := normalizeEndpointCapability(allowName, method.Token())
	if err != nil {
		return endpointError(op, "", err)
	}
	if len(media) > endpointCapabilityLimit {
		return endpointError(op, "", ErrEndpointCapacity)
	}
	ranges := make([][]byte, len(media))
	for i, value := range media {
		ranges[i], err = normalizeEndpointCapability(acceptName, value)
		if err != nil {
			return endpointError(op, "", err)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return endpointError(op, "", ErrEndpointClosed)
	}
	options := e.capabilities[supported]
	methods := e.capabilities[allow]
	optionValues, _ := options.ListValues()
	methodValues, _ := methods.ListValues()
	if !hasEndpointCapabilityValue(optionValues, optionItem, true) {
		options, err = appendEndpointCapabilityValues(supportedName, optionValues, [][]byte{optionItem}, e.limits.CapabilityItems)
		if err != nil {
			return endpointError(op, "", err)
		}
	}
	if !hasEndpointCapabilityValue(methodValues, methodItem, false) {
		methods, err = appendEndpointCapabilityValues(allowName, methodValues, [][]byte{methodItem}, e.limits.CapabilityItems)
		if err != nil {
			return endpointError(op, "", err)
		}
	}
	if len(ranges) != 0 {
		current, _ := e.capabilities[accept].ListValues()
		added := ranges[:0]
		for _, item := range ranges {
			if !hasEndpointCapabilityValue(current, item, false) && !hasEndpointCapabilityValue(added, item, false) {
				added = append(added, item)
			}
		}
		if len(added) != 0 {
			header, err := appendEndpointCapabilityValues(acceptName, current, added, e.limits.CapabilityItems)
			if err != nil {
				return endpointError(op, "", err)
			}
			e.capabilities[accept] = header
		}
	}
	e.capabilities[supported], e.capabilities[allow] = options, methods
	return nil
}

func normalizeEndpointCapability(name string, value []byte) ([]byte, error) {
	header, consumed, err := sip.ParseHeaderValue([]byte(name), value)
	if err != nil {
		return nil, err
	}
	list, _ := header.ListValues()
	if consumed != len(value) || len(list) != 1 || bytes.ContainsAny(value, "\r\n") {
		return nil, errors.New("each capability value must contain one list item")
	}
	return list[0], nil
}

func appendEndpointCapabilityValues(name string, previous, added [][]byte, limit int) (sip.Header, error) {
	if len(added) > limit-len(previous) {
		return sip.Header{}, ErrEndpointCapacity
	}
	joined := bytes.Join(append(previous, added...), []byte(", "))
	header, _, err := sip.ParseHeaderValue([]byte(name), joined)
	return header, err
}

// Capability returns an owned typed snapshot of one capability list. The
// second result reports presence in a live endpoint.
func (e *Endpoint) Capability(kind sip.HeaderType) (sip.Header, bool) {
	header, ok := e.capability(kind)
	if !ok {
		return sip.Header{}, false
	}
	return header.Clone(), true
}

// HasCapability reports whether the selected list contains the complete value
// under ASCII case folding.
func (e *Endpoint) HasCapability(kind sip.HeaderType, value []byte) bool {
	header, ok := e.capability(kind)
	if !ok {
		return false
	}
	entries, _ := header.ListValues()
	return hasEndpointCapabilityValue(entries, value, true)
}

func hasEndpointCapabilityValue(entries [][]byte, value []byte, fold bool) bool {
	for _, entry := range entries {
		if bytes.Equal(entry, value) || (fold && text.CompareFold(entry, value) == 0) {
			return true
		}
	}
	return false
}

func (e *Endpoint) capability(kind sip.HeaderType) (sip.Header, bool) {
	index, name := endpointCapabilityIndex(kind)
	if e == nil || name == "" {
		return sip.Header{}, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return sip.Header{}, false
	}
	header := e.capabilities[index]
	return header, header.Type() == kind
}

func endpointCapabilityIndex(kind sip.HeaderType) (int, string) {
	switch kind {
	case sip.HeaderAccept:
		return 0, "Accept"
	case sip.HeaderAllow:
		return 1, "Allow"
	case sip.HeaderSupported:
		return 2, "Supported"
	default:
		return 0, ""
	}
}
