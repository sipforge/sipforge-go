// Package sip provides standalone types and codecs for SIP signaling.
package sip

import (
	"bytes"
	"errors"
	"net/netip"
	"slices"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/text"
)

// SIPURI represents a SIP or SIPS URI. Its zero value is invalid. ParseSIPURI
// borrows the input. NewSIPURI, Clone and AssignFrom own their component data.
// Concurrent reads require stable inputs. Mutating a URI requires exclusive
// access and invalidates borrowed component views. Use Clone for independent
// ownership.
type SIPURI sipURI

// SIPURIScheme identifies the scheme of a SIPURI.
type SIPURIScheme string

const (
	// SchemeSIP selects the sip scheme.
	SchemeSIP SIPURIScheme = "sip"
	// SchemeSIPS selects the sips scheme.
	SchemeSIPS SIPURIScheme = "sips"
)

// SIPURIParseOptions selects the accepted form of a standalone URI.
type SIPURIParseOptions struct {
	// FromOrTo requires a bare From or To URI without a parameter or header suffix.
	FromOrTo bool
}

// SIPURIComponents contains decoded components, with host spelling preserved.
type SIPURIComponents struct {
	Scheme SIPURIScheme
	// User and Password use nil for absence. A present user must be nonempty.
	User, Password []byte
	// Host contains a hostname or numeric literal without IPv6 brackets.
	Host []byte
	// Port is zero when absent or explicitly set to zero.
	Port uint16
	// HasPort distinguishes an explicit port from absence.
	HasPort bool
	// Parameters and Headers retain their respective input order.
	Parameters []SIPURIParameter
	Headers    []SIPURIHeader
}

// SIPURIParameter describes a decoded URI parameter.
type SIPURIParameter struct {
	Name, Value []byte
	// HasValue records an equals delimiter. A bare parameter has a nil value.
	HasValue bool
}

// SIPURIHeader describes a decoded URI header. Its value may be empty.
type SIPURIHeader struct {
	Name, Value []byte
}

// SIPURIContext selects the operation context for URI utility behavior.
type SIPURIContext uint8

const (
	// SIPURIOther includes all utility components.
	SIPURIOther SIPURIContext = iota
	// SIPURIRequest selects Request-URI utility behavior.
	SIPURIRequest
	// SIPURIFromTo selects From or To utility behavior.
	SIPURIFromTo
	// SIPURIContact selects Contact utility behavior.
	SIPURIContact
	// SIPURIRoute selects Route or Record-Route utility behavior.
	SIPURIRoute
)

// SIPURIProtocolField selects protocol rendering for a particular SIP field.
type SIPURIProtocolField uint8

const (
	// SIPURIUtility selects utility rendering.
	SIPURIUtility SIPURIProtocolField = iota
	// SIPURIProtocolRequest selects protocol rendering for a Request-URI.
	SIPURIProtocolRequest
	// SIPURIProtocolFromTo selects protocol rendering for From or To.
	SIPURIProtocolFromTo
	// SIPURIProtocolRegistrationContact selects rendering for a registration Contact.
	SIPURIProtocolRegistrationContact
	// SIPURIProtocolRedirectionContact selects rendering for a redirection Contact.
	SIPURIProtocolRedirectionContact
	// SIPURIProtocolDialogContact selects rendering for a dialog Contact.
	SIPURIProtocolDialogContact
	// SIPURIProtocolRoute selects protocol rendering for Route.
	SIPURIProtocolRoute
	// SIPURIProtocolRecordRoute selects protocol rendering for Record-Route.
	SIPURIProtocolRecordRoute
)

// SIPURIWriteOptions selects utility or protocol rendering.
type SIPURIWriteOptions struct {
	// Context selects the operation context in utility mode.
	Context SIPURIContext
	// ProtocolField selects protocol mode when it is other than SIPURIUtility.
	ProtocolField SIPURIProtocolField
	// IncludeFromToPort enables positive port output in the utility From or To context.
	IncludeFromToPort bool
}

// SIPURIMatchOptions selects utility or protocol URI comparison.
type SIPURIMatchOptions struct {
	// Context selects the operation context in utility mode.
	Context SIPURIContext
	// Protocol selects protocol matching.
	Protocol bool
	// HeaderEqual compares the values of one URI header field. Its inputs are
	// borrowed read-only decoded bytes for the call. Known names use their
	// canonical spelling. The callback must be
	// pure, deterministic and symmetric. It may be called repeatedly, in any
	// order.
	// A nil callback compares Priority values with ASCII case folding and
	// compares other values exactly.
	HeaderEqual func(name, left, right []byte) bool
}

// ParseSIPURI parses exactly src and returns nil on error. Keep src unchanged
// while the result or any view of it is in use.
func ParseSIPURI(src []byte, options SIPURIParseOptions) (*SIPURI, error) {
	uri, err := parseSIPURI(src, options.FromOrTo)
	return (*SIPURI)(uri), err
}

// NewSIPURI constructs an owned URI from decoded components. The caller must
// keep the input stable during the call and can reuse it afterward. The
// function returns nil on invalid components or an unsupported scheme.
func NewSIPURI(components SIPURIComponents) (*SIPURI, error) {
	if !validSIPURIScheme(components.Scheme) {
		return nil, errors.New("invalid SIP URI scheme")
	}
	if components.User == nil && components.Password != nil {
		return nil, errors.New("SIP URI password requires a user")
	}
	if components.Port != 0 && !components.HasPort {
		return nil, errors.New("nonzero SIP URI port requires HasPort")
	}
	if bytes.ContainsAny(components.Host, "[]") {
		return nil, errors.New("SIP URI construction requires unbracketed host text")
	}

	data := append([]byte(components.Scheme), ':')
	unreserved := text.ASCIILetters().Union(text.ASCIIDigits()).Union(text.NewByteSet(uriUnreservedMarks))
	if components.User != nil {
		data = appendURIComponent(data, components.User, unreserved.Union(text.NewByteSet(uriUserExtra)))
		if components.Password != nil {
			data = append(data, ':')
			data = appendURIComponent(data, components.Password, unreserved.Union(text.NewByteSet(uriPasswordExtra)))
		}
		data = append(data, '@')
	}
	hostStart := len(data)
	if bytes.IndexByte(components.Host, ':') >= 0 {
		data = append(data, '[')
		data = append(data, components.Host...)
		data = append(data, ']')
	} else {
		data = append(data, components.Host...)
	}
	// Validate the isolated host before parsing delimiters in the full URI.
	if _, err := parseURIHost(data[hostStart:]); err != nil {
		return nil, err
	}
	if components.HasPort {
		data = append(data, ':')
		data = strconv.AppendUint(data, uint64(components.Port), 10)
	}
	if len(components.Parameters) > 0 {
		allowed := unreserved.Union(text.NewByteSet(uriParameterExtra))
		for _, parameter := range components.Parameters {
			if !parameter.HasValue && len(parameter.Value) != 0 {
				return nil, errors.New("SIP URI parameter data requires HasValue")
			}
			data = append(data, ';')
			data = appendURIComponent(data, parameter.Name, allowed)
			if parameter.HasValue {
				data = append(data, '=')
				data = appendURIComponent(data, parameter.Value, allowed)
			}
		}
	}
	if len(components.Headers) > 0 {
		allowed := unreserved.Union(text.NewByteSet(uriHeaderExtra))
		data = append(data, '?')
		for i, header := range components.Headers {
			if i != 0 {
				data = append(data, '&')
			}
			data = appendURIComponent(data, header.Name, allowed)
			data = append(data, '=')
			data = appendURIComponent(data, header.Value, allowed)
		}
	}
	return ParseSIPURI(data, SIPURIParseOptions{})
}

func appendURIComponent(dst, src []byte, allowed text.ByteSet) []byte {
	// Write literal runs in place. Escaping a single byte into fixed-size
	// scratch keeps capacity arithmetic local to the append operation.
	var escaped [3]byte
	start := 0
	for i, b := range src {
		if allowed.Has(b) {
			continue
		}
		dst = append(dst, src[start:i]...)
		n, _ := text.EncodePercent(escaped[:], src[i:i+1], allowed)
		dst = append(dst, escaped[:n]...)
		start = i + 1
	}
	return append(dst, src[start:]...)
}

// Components returns an independent snapshot of the decoded URI components.
// A nil or invalid receiver returns a zero snapshot.
func (u *SIPURI) Components() SIPURIComponents {
	if !u.valid() {
		return SIPURIComponents{}
	}
	components := SIPURIComponents{
		Scheme:   SchemeSIP,
		User:     bytes.Clone(u.user.value),
		Password: bytes.Clone(u.password.value),
		Host:     bytes.Clone(u.host.text),
		Port:     u.port,
		HasPort:  u.portPresent,
	}
	if u.secure {
		components.Scheme = SchemeSIPS
	}
	if len(u.parameters) > 0 {
		components.Parameters = make([]SIPURIParameter, len(u.parameters))
		for i, p := range u.parameters {
			components.Parameters[i] = SIPURIParameter{
				Name:     bytes.Clone(p.name.value),
				Value:    bytes.Clone(p.value.value),
				HasValue: p.hasValue,
			}
		}
	}
	if len(u.headers) > 0 {
		components.Headers = make([]SIPURIHeader, len(u.headers))
		for i, h := range u.headers {
			components.Headers[i] = SIPURIHeader{
				Name:  bytes.Clone(h.name.value),
				Value: bytes.Clone(h.value.value),
			}
		}
	}
	return components
}

// Parameter returns the first value with the given decoded, ASCII-insensitive
// name as a read-only view with capacity equal to its length. A bare parameter
// returns nil and true. A nil or invalid receiver reports absence.
func (u *SIPURI) Parameter(name string) ([]byte, bool) {
	if u.valid() {
		if parameter := (*sipURI)(u).firstURIParameter(name); parameter != nil {
			return slices.Clip(parameter.value.value), true
		}
	}
	return nil, false
}

// TTL returns the first parsed numeric TTL and whether it is present.
// A nil or invalid receiver reports absence.
func (u *SIPURI) TTL() (value uint8, present bool) {
	if !u.valid() {
		return 0, false
	}
	return u.ttl, u.ttlPresent
}

// LooseRouting reports whether the URI has a bare lr parameter.
// A nil or invalid receiver reports false.
func (u *SIPURI) LooseRouting() bool {
	if !u.valid() {
		return false
	}
	for _, parameter := range u.parameters {
		if !parameter.hasValue && text.CompareFold(parameter.name.value, []byte("lr")) == 0 {
			return true
		}
	}
	return false
}

// Clone returns an owned copy preserving the complete URI.
// A nil or invalid receiver returns nil.
func (u *SIPURI) Clone() *SIPURI {
	if !u.valid() {
		return nil
	}
	return (*SIPURI)((*sipURI)(u).clone())
}

// SetScheme changes the scheme and preserves the components. It returns an
// error for a nil or invalid receiver or an unsupported scheme.
func (u *SIPURI) SetScheme(scheme SIPURIScheme) error {
	if !u.valid() || !validSIPURIScheme(scheme) {
		return errors.New("changing the SIP URI scheme requires a valid URI and scheme")
	}
	u.secure = scheme == SchemeSIPS
	return nil
}

// AssignFrom replaces the components with an owned copy of source and
// preserves the receiver's scheme. Both URIs must be valid.
func (u *SIPURI) AssignFrom(source *SIPURI) error {
	if !u.valid() || !source.valid() {
		return errors.New("SIP URI assignment requires valid source and destination URIs")
	}
	cloned := (*sipURI)(source).clone()
	cloned.secure = u.secure
	*u = SIPURI(*cloned)
	return nil
}

// Match compares two URIs under the selected options. A nil or invalid URI
// never matches.
func (u *SIPURI) Match(other *SIPURI, options SIPURIMatchOptions) bool {
	if !u.valid() || !other.valid() {
		return false
	}
	equalHeader := uriHeaderComparison{callback: options.HeaderEqual, defaultRules: options.HeaderEqual == nil}
	if options.Protocol {
		return (*sipURI)(u).matchProtocolSIPURI((*sipURI)(other), equalHeader)
	}
	return (*sipURI)(u).matchSIPURI((*sipURI)(other), uriContext(options.Context), equalHeader)
}

func defaultURIHeaderEqual(name, left, right []byte) bool {
	if text.CompareFold(name, []byte("Priority")) == 0 {
		return text.CompareFold(left, right) == 0
	}
	return bytes.Equal(left, right)
}

// WriteToBuffer writes a counted URI into dst and returns the byte count.
// The destination must be separate from any source storage borrowed by u.
// Insufficient length returns io.ErrShortBuffer and zero. The destination
// can contain partial output on error.
func (u *SIPURI) WriteToBuffer(dst []byte, options SIPURIWriteOptions) (int, error) {
	if !u.valid() {
		return 0, errors.New("cannot write an invalid SIP URI")
	}
	if options.ProtocolField != SIPURIUtility {
		field := uriProtocolField(options.ProtocolField - SIPURIProtocolRequest)
		return (*sipURI)(u).writeProtocolSIPURI(dst, field)
	}
	return (*sipURI)(u).writeSIPURI(dst, uriContext(options.Context), options.IncludeFromToPort)
}

// ValidateTransport checks the selected transport and its reliability
// against the URI. Supply the actual resolved maddr when the URI uses TTL.
// A nil or invalid receiver returns an error.
func (u *SIPURI) ValidateTransport(transport string, reliable bool, resolvedMaddr netip.Addr) error {
	if !u.valid() {
		return errors.New("cannot validate transport for an invalid SIP URI")
	}
	return (*sipURI)(u).validateSIPURITransport(transport, reliable, resolvedMaddr)
}

func validSIPURIScheme(scheme SIPURIScheme) bool {
	return scheme == SchemeSIP || scheme == SchemeSIPS
}

func (u *SIPURI) valid() bool {
	return u != nil && len(u.host.text) > 0
}
