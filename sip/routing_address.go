package sip

import (
	"bytes"
	"errors"
	"math"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

// AddressHeader is the typed value of a From, To, Contact, Route or
// Record-Route row. Keep the parent header's input and any parser scratch
// stable while using the address or its read-only byte views.
type AddressHeader struct {
	sipTarget     sipURI
	otherTarget   uriValue
	display       []byte
	parameters    []routingParameter
	tag           []byte
	preference    uint16
	expires       uint32
	wildcard      bool
	hasPreference bool
	hasExpires    bool
}

// URI returns an independent snapshot of the bare address URI, or nil for a
// Contact wildcard.
func (a *AddressHeader) URI() *URI {
	if a == nil || a.wildcard {
		return nil
	}
	target := a.targetURI()
	if !target.isBare() {
		return nil
	}
	return (*URI)(target.clone())
}

// DisplayName returns the display spelling as a read-only view. Quoted
// escape pairs are retained, and the enclosing quotation marks are excluded.
func (a *AddressHeader) DisplayName() []byte {
	if a == nil {
		return nil
	}
	return slices.Clip(a.display)
}

// Wildcard reports whether the address is a solitary Contact asterisk.
func (a *AddressHeader) Wildcard() bool {
	return a != nil && a.wildcard
}

// Tag returns a read-only view of the From or To tag and whether it is present.
func (a *AddressHeader) Tag() ([]byte, bool) {
	if a == nil || a.tag == nil {
		return nil, false
	}
	return slices.Clip(a.tag), true
}

// Preference returns the explicit Contact preference in thousandths.
// The boolean distinguishes an omitted preference from explicit zero.
func (a *AddressHeader) Preference() (uint16, bool) {
	if a == nil {
		return 0, false
	}
	return a.preference, a.hasPreference
}

// Expires returns the explicit Contact expiry interval in seconds.
// The boolean distinguishes an omitted expiry from explicit zero.
func (a *AddressHeader) Expires() (uint32, bool) {
	if a == nil {
		return 0, false
	}
	return a.expires, a.hasExpires
}

// Parameters returns an independent snapshot of the ordered field parameters.
func (a *AddressHeader) Parameters() []HeaderParameter {
	if a == nil {
		return nil
	}
	return snapshotRoutingParameters(a.parameters)
}

// ParseAddressValue parses a complete generic SIP address value. It accepts a
// bare URI or a name-address followed by generic field parameters. Keep src
// stable while using the result or its borrowed display name.
func ParseAddressValue(src []byte) (*AddressHeader, error) {
	address := new(AddressHeader)
	if err := parseRoutingAddressInto(src, messageHeaderGeneric, address); err != nil {
		return nil, err
	}
	if err := validateRoutingParameters(address.parameters); err != nil {
		return nil, err
	}
	return address, nil
}

func parseRoutingAddressInto(src []byte, kind messageHeaderKind, address *AddressHeader) error {
	address.reset()
	src = bytes.Trim(src, " \t")
	if len(src) == 0 {
		return errors.New("SIP address header is empty")
	}
	if kind == messageHeaderContact && bytes.Equal(src, []byte("*")) {
		address.wildcard = true
		return nil
	}
	open, display, err := routingAddressBracket(src)
	if err != nil {
		return err
	}
	var targetText, fieldParameters []byte
	if open >= 0 {
		closeOffset := bytes.IndexByte(src[open+1:], '>')
		if closeOffset < 0 {
			return errors.New("SIP address header is missing its closing bracket")
		}
		end := open + closeOffset + 2
		address.display = display
		targetText = src[open+1 : end-1 : end-1]
		fieldParameters = src[end:]
	} else {
		if kind == messageHeaderRoute || kind == messageHeaderRecordRoute {
			return errors.New("SIP route header requires a name-address")
		}
		targetText = src
		if semicolon := bytes.IndexByte(src, ';'); semicolon >= 0 {
			targetText = bytes.TrimRight(src[:semicolon], " \t")
			fieldParameters = src[semicolon:]
		}
		if bytes.ContainsAny(targetText, ",?") {
			return errors.New("SIP address header requires brackets around this URI")
		}
	}
	if err := address.parseTarget(targetText); err != nil {
		return err
	}
	if err := parseRoutingParametersInto(fieldParameters, &address.parameters); err != nil {
		return err
	}
	for _, parameter := range address.parameters {
		value := parameter.value
		if len(value) != 0 && value[0] != '"' && value[0] != '[' && bytes.IndexByte(value, ':') >= 0 {
			return errors.New("SIP address field parameter IPv6 literals require brackets")
		}
		if err := address.projectParameter(kind, parameter); err != nil {
			return err
		}
	}
	return nil
}

func (a *AddressHeader) reset() {
	*a = AddressHeader{parameters: resetRoutingParameters(a.parameters)}
}

func (a *AddressHeader) parseTarget(src []byte) error {
	scheme, _, _ := bytes.Cut(src, []byte(":"))
	if text.CompareFold(scheme, []byte("sip")) == 0 || text.CompareFold(scheme, []byte("sips")) == 0 {
		target, err := parseSIPURIValue(src, false)
		if err != nil {
			return err
		}
		a.sipTarget = target
		return nil
	}
	target, err := parseBareURIValue(src, false)
	if err != nil {
		return err
	}
	if opaque := target.opaque; opaque != nil && !validAbsoluteOpaqueContent(opaque.content) {
		return errors.New("invalid absolute URI in SIP address header")
	}
	a.otherTarget = *target
	return nil
}

func (a *AddressHeader) targetURI() uriValue {
	if target := (*SIPURI)(&a.sipTarget); target.valid() {
		return uriValue{sip: target}
	}
	return a.otherTarget
}

// routingAddressBracket identifies the angle bracket that opens a name-address.
// A bracket inside a quoted display name or a bare address's field parameters
// does not start the URI.
func routingAddressBracket(src []byte) (int, []byte, error) {
	if src[0] == '"' {
		display, suffix, err := parseQuotedURIName(src)
		if err != nil {
			return -1, nil, err
		}
		suffix = bytes.TrimLeft(suffix, " \t")
		if len(suffix) == 0 || suffix[0] != '<' {
			return -1, nil, errors.New("quoted SIP display name requires an opening bracket")
		}
		return len(src) - len(suffix), display, nil
	}
	if index := bytes.IndexAny(src, "<;,?"); index >= 0 && src[index] == '<' {
		display := bytes.Trim(src[:index], " \t")
		if len(display) != 0 && src[index-1] != ' ' && src[index-1] != '\t' {
			return -1, nil, errors.New("unquoted SIP display name requires whitespace before the bracket")
		}
		for _, b := range display {
			if b != ' ' && b != '\t' && !messageTokenByte(b) {
				return -1, nil, errors.New("invalid SIP display name")
			}
		}
		if len(display) == 0 {
			return index, nil, nil
		}
		return index, slices.Clip(display), nil
	}
	return -1, nil, nil
}

func (a *AddressHeader) projectParameter(kind messageHeaderKind, parameter routingParameter) error {
	switch kind {
	case messageHeaderFrom, messageHeaderTo:
		if text.CompareFold(parameter.name, []byte("tag")) != 0 {
			break
		}
		if !parameter.hasValue || !validMessageToken(parameter.value) {
			return errors.New("invalid SIP address tag")
		}
		if a.tag == nil {
			a.tag = parameter.value
		}
	case messageHeaderContact:
		switch {
		case text.CompareFold(parameter.name, []byte("q")) == 0:
			preference, ok := parseContactPreference(parameter.value)
			if !parameter.hasValue || !ok {
				return errors.New("invalid SIP Contact preference")
			}
			if !a.hasPreference {
				a.preference, a.hasPreference = preference, true
			}
		case text.CompareFold(parameter.name, []byte("expires")) == 0:
			expires, ok := parseURIUint(parameter.value, math.MaxUint32)
			if !parameter.hasValue || !ok {
				return errors.New("invalid SIP Contact expiry interval")
			}
			if !a.hasExpires {
				a.expires, a.hasExpires = uint32(expires), true
			}
		}
	}
	return nil
}

func parseContactPreference(src []byte) (uint16, bool) {
	if len(src) == 0 || len(src) > 5 || src[0] != '0' && src[0] != '1' {
		return 0, false
	}
	value := uint16(src[0]-'0') * 1000
	if len(src) == 1 {
		return value, true
	}
	if src[1] != '.' {
		return 0, false
	}
	scale := uint16(100)
	for _, digit := range src[2:] {
		if !uriDigit(digit) || src[0] == '1' && digit != '0' {
			return 0, false
		}
		value += uint16(digit-'0') * scale
		scale /= 10
	}
	return value, true
}

func (a *AddressHeader) clone() *AddressHeader {
	if a == nil {
		return nil
	}
	owned := *a
	target := a.targetURI()
	if target.sip != nil {
		owned.sipTarget = sipURI(*target.sip.Clone())
	} else if target.isBare() {
		owned.otherTarget = *target.clone()
	}
	owned.display = slices.Clip(bytes.Clone(a.display))
	owned.parameters = cloneRoutingParameters(a.parameters)
	owned.tag = slices.Clip(bytes.Clone(a.tag))
	return &owned
}

func (a *AddressHeader) write(w *sipURIWriter, options SIPURIWriteOptions) error {
	if a == nil {
		return errors.New("missing typed SIP address")
	}
	if a.wildcard {
		w.put([]byte("*"))
		return nil
	}
	if err := validateRoutingParameters(a.parameters); err != nil {
		return err
	}
	if a.display != nil {
		w.put([]byte{'"'})
		w.put(a.display)
		w.put([]byte("\" "))
	}
	w.put([]byte{'<'})
	target := a.targetURI()
	if err := emitRoutingURI(w, &target, options); err != nil {
		return err
	}
	w.put([]byte{'>'})
	for _, parameter := range a.parameters {
		putRoutingParameter(w, parameter)
	}
	return nil
}
