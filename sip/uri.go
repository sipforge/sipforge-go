package sip

import (
	"bytes"
	"errors"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

// URI represents a SIP/SIPS URI, telephone URI, opaque URI or name-address.
// Its zero value is invalid. ParseURI borrows the input. Concurrent reads
// require stable inputs. Mutating a URI or its child requires exclusive access
// and invalidates borrowed views. Use Clone for independent ownership.
type URI uriValue

// URIKind identifies the form of a URI.
type URIKind uint8

const (
	// URIInvalid identifies a missing or invalid URI.
	URIInvalid URIKind = iota
	// URISIP identifies a SIP or SIPS URI.
	URISIP
	// URITelephone identifies a TEL URI.
	URITelephone
	// URIOpaque identifies an opaque URI with another scheme.
	URIOpaque
	// URINameAddress identifies a name-address wrapper.
	URINameAddress
)

// URIParseOptions selects the accepted form of a standalone URI.
type URIParseOptions struct {
	// FromOrTo applies bare From or To restrictions to SIP/SIPS and TEL.
	// A bracketed child is parsed with its full URI parameters.
	FromOrTo bool
	// ForceNameAddress wraps a valid bare URI with an empty display name.
	ForceNameAddress bool
}

// TelephoneURIComponents holds decoded TEL components and extension parameters.
type TelephoneURIComponents struct {
	// Number retains the subscriber spelling, including visual separators.
	Number []byte
	// Empty recognized components mean absence.
	Extension, ISDNSubaddress, PhoneContext []byte
	// Parameters holds extension parameters in the URI's stored order.
	Parameters []URIParameter
}

// URIParameter describes a decoded telephone URI extension parameter.
type URIParameter struct {
	Name, Value []byte
	// HasValue records an equals delimiter. A bare parameter has a nil value.
	HasValue bool
}

// ParseURI parses the counted span src and returns nil on error. Keep src
// unchanged while the result or a borrowed view is in use.
func ParseURI(src []byte, options URIParseOptions) (*URI, error) {
	uri, err := parseURIValue(src, options.FromOrTo, options.ForceNameAddress)
	return (*URI)(uri), err
}

// NewTelephoneURI constructs an owned TEL URI with standard parameter order.
// It returns nil on invalid components. Keep the inputs stable during the call.
func NewTelephoneURI(components TelephoneURIComponents) (*URI, error) {
	parameters := make([]uriPair, len(components.Parameters))
	for i, parameter := range components.Parameters {
		parameters[i] = uriPair{
			name:     uriComponent{value: parameter.Name},
			value:    uriComponent{value: parameter.Value},
			hasValue: parameter.HasValue,
		}
	}
	telephone, err := constructTelephoneURI(
		components.Number, components.Extension, components.ISDNSubaddress, components.PhoneContext, parameters,
	)
	if err != nil {
		return nil, err
	}
	return &URI{telephone: telephone}, nil
}

// NewNameAddress constructs an empty name-address. SetNameAddress and
// AssignFrom can populate it.
func NewNameAddress() *URI {
	return (*URI)(newNameAddressValue())
}

// CompareTelephoneNumbers returns a negative number, zero, or a positive
// number according to the order of the inputs after ignoring visual separators
// and folding ASCII case. A leading plus is significant.
func CompareTelephoneNumbers(left, right []byte) int {
	return compareTelephoneNumber(left, right)
}

// Kind returns the URI form. A nil or invalid receiver returns URIInvalid.
func (u *URI) Kind() URIKind {
	switch {
	case u == nil:
		return URIInvalid
	case u.sip.valid():
		return URISIP
	case u.telephone != nil:
		return URITelephone
	case u.opaque != nil:
		return URIOpaque
	case u.nameAddress != nil:
		return URINameAddress
	default:
		return URIInvalid
	}
}

// Scheme returns the URI scheme. A name-address uses its child's scheme.
// A missing URI or child has an empty scheme.
func (u *URI) Scheme() string {
	return (*uriValue)(u).scheme()
}

// Underlying returns the existing child of a name-address or u itself for a
// bare URI. A missing or invalid URI or child returns nil. The returned URI
// shares storage with u. A name-address child must stay bare.
func (u *URI) Underlying() *URI {
	if u.Kind() == URIInvalid {
		return nil
	}
	return (*URI)((*uriValue)(u).underlying())
}

// AsSIPURI returns the existing SIP/SIPS value for a bare URI of that kind.
// Mutating the returned value affects u. For a wrapper, call Underlying first.
func (u *URI) AsSIPURI() (*SIPURI, bool) {
	if u == nil || !u.sip.valid() {
		return nil, false
	}
	return u.sip, true
}

// TelephoneComponents returns an independent snapshot of a bare TEL URI.
// Other kinds and a nil receiver return a zero snapshot and false.
func (u *URI) TelephoneComponents() (TelephoneURIComponents, bool) {
	if u == nil || u.telephone == nil {
		return TelephoneURIComponents{}, false
	}
	telephone := u.telephone
	components := TelephoneURIComponents{
		Number:         bytes.Clone(telephone.number),
		Extension:      bytes.Clone(telephone.extension.value),
		ISDNSubaddress: bytes.Clone(telephone.isub.value),
		PhoneContext:   bytes.Clone(telephone.context.value),
	}
	if len(telephone.parameters) > 0 {
		components.Parameters = make([]URIParameter, len(telephone.parameters))
		for i, parameter := range telephone.parameters {
			components.Parameters[i] = URIParameter{
				Name:     bytes.Clone(parameter.name.value),
				Value:    bytes.Clone(parameter.value.value),
				HasValue: parameter.hasValue,
			}
		}
	}
	return components, true
}

// OpaqueContent returns the content of a bare opaque URI as a read-only view
// with capacity equal to its length. Other kinds report absence.
func (u *URI) OpaqueContent() ([]byte, bool) {
	if u == nil || u.opaque == nil {
		return nil, false
	}
	return slices.Clip(u.opaque.content), true
}

// DisplayName returns the raw display spelling of a name-address, which may
// be empty. The view is read-only and its capacity equals its length. Other
// kinds report absence.
func (u *URI) DisplayName() ([]byte, bool) {
	if u == nil || u.nameAddress == nil {
		return nil, false
	}
	return slices.Clip(u.nameAddress.display), true
}

// SetNameAddress populates a name-address receiver with owned copies of a
// display name and a valid bare child URI. Supply display as the raw inside of
// a quoted name, including any quoted pairs. Invalid inputs return an error
// before changing the receiver.
func (u *URI) SetNameAddress(display []byte, child *URI) error {
	return (*uriValue)(u).setNameAddress(display, (*uriValue)(child))
}

// AssignFrom copies the display name and child of a populated name-address
// into a name-address receiver. The copy owns its storage. Invalid inputs
// return an error before changing the receiver.
func (u *URI) AssignFrom(source *URI) error {
	return (*uriValue)(u).assignNameAddress((*uriValue)(source))
}

// Clone returns an owned copy of the URI, including an empty name-address.
// A nil or invalid receiver or a name-address with an invalid child returns nil.
func (u *URI) Clone() *URI {
	if u.Kind() == URIInvalid {
		return nil
	}
	if wrapper := u.nameAddress; wrapper != nil && wrapper.child != nil && wrapper.bareChild() == nil {
		return nil
	}
	return (*URI)((*uriValue)(u).clone())
}

// CloneRequestTarget returns an owned bare URI suitable for request
// preparation. For SIP and SIPS it removes the header query and method
// parameter. A missing or invalid underlying URI returns nil.
func (u *URI) CloneRequestTarget() *URI {
	target := u.Underlying()
	if target == nil || target.sip == nil {
		return target.Clone()
	}
	bare := *target.sip
	bare.headers = nil
	cloned := bare.Clone()
	cloned.parameters = slices.DeleteFunc(cloned.parameters, func(parameter uriPair) bool {
		return text.CompareFold(parameter.name.value, []byte("method")) == 0
	})
	return &URI{sip: cloned}
}

// Match compares URIs of the same kind under the selected options. A missing
// or invalid URI never matches. Name-addresses compare the display spelling
// exactly and use the same options for their children.
func (u *URI) Match(other *URI, options SIPURIMatchOptions) bool {
	if !options.Protocol && options.Context > SIPURIRoute {
		return false
	}
	return (*uriValue)(u).match((*uriValue)(other), options)
}

// WriteToBuffer writes a counted URI into dst and returns the byte count.
// A Request-URI context writes only the child of a name-address. Keep dst
// separate from any source storage borrowed by u. Insufficient length returns
// zero and io.ErrShortBuffer. The destination can contain partial output on
// error.
func (u *URI) WriteToBuffer(dst []byte, options SIPURIWriteOptions) (int, error) {
	if options.ProtocolField > SIPURIProtocolRecordRoute {
		return 0, errors.New("invalid URI protocol field")
	}
	if options.ProtocolField == SIPURIUtility && options.Context > SIPURIRoute {
		return 0, errors.New("invalid URI rendering context")
	}
	return (*uriValue)(u).write(dst, options)
}
