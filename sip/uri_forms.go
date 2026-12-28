package sip

import (
	"bytes"
	"errors"
	"io"
	"net/netip"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/internal/text"
)

type uriValue struct {
	sip         *SIPURI
	telephone   *telephoneURI
	opaque      *opaqueURI
	nameAddress *nameAddressValue
}

type opaqueURI struct {
	scheme  []byte
	content []byte
}

type nameAddressValue struct {
	display []byte
	child   *uriValue
}

// The public child can be replaced by assignment. Check that it is still
// bare before delegating operations through the wrapper.
func (u *nameAddressValue) bareChild() *uriValue {
	if !u.child.isBare() {
		return nil
	}
	return u.child
}

func (u *uriValue) isBare() bool {
	return u != nil && u.nameAddress == nil && (u.sip.valid() || u.telephone != nil || u.opaque != nil)
}

func parseURIValue(src []byte, fromTo, forceNameAddress bool) (*uriValue, error) {
	trimmed := bytes.Trim(src, " \t")
	if len(trimmed) == 0 {
		return nil, errors.New("URI is empty")
	}
	if trimmed[0] == '"' || bytes.ContainsAny(trimmed, "<>") {
		return parseNameAddressValue(trimmed)
	}
	uri, err := parseBareURIValue(src, fromTo)
	if err != nil {
		return nil, err
	}
	if forceNameAddress {
		return &uriValue{nameAddress: &nameAddressValue{child: uri}}, nil
	}
	return uri, nil
}

func parseBareURIValue(src []byte, fromTo bool) (*uriValue, error) {
	scheme, body, found := bytes.Cut(src, []byte(":"))
	if !found || !validFallbackScheme(scheme) {
		return nil, errors.New("invalid or missing URI scheme")
	}
	switch {
	case text.CompareFold(scheme, []byte("sip")) == 0 || text.CompareFold(scheme, []byte("sips")) == 0:
		uri, err := ParseSIPURI(src, SIPURIParseOptions{FromOrTo: fromTo})
		if err != nil {
			return nil, err
		}
		return &uriValue{sip: uri}, nil
	case text.CompareFold(scheme, []byte("tel")) == 0:
		if fromTo && bytes.IndexByte(body, ';') >= 0 {
			return nil, errors.New("bare From or To TEL URI has a parameter suffix")
		}
		uri, err := parseTelephoneURI(body)
		if err != nil {
			return nil, err
		}
		return &uriValue{telephone: uri}, nil
	default:
		if !validOpaqueContent(body) {
			return nil, errors.New("invalid opaque URI content")
		}
		return &uriValue{opaque: &opaqueURI{scheme: slices.Clip(scheme), content: slices.Clip(body)}}, nil
	}
}

func validFallbackScheme(scheme []byte) bool {
	if len(scheme) == 0 || !uriAlpha(scheme[0]) {
		return false
	}
	for _, b := range scheme[1:] {
		if !uriAlphanum(b) && b != '+' && b != '-' && b != '.' {
			return false
		}
	}
	return true
}

func validOpaqueContent(content []byte) bool {
	if len(content) == 0 || bytes.IndexFunc(content, unicode.IsSpace) >= 0 {
		return false
	}
	for _, b := range content {
		if b < 0x20 || b == 0x7f || b == '<' || b == '>' {
			return false
		}
	}
	return true
}

const uriSubDelimiters = "!$&'()*+,;="

func validAbsoluteOpaqueContent(content []byte) bool {
	path, query, _ := bytes.Cut(content, []byte("?"))
	if afterSlashes, ok := bytes.CutPrefix(path, []byte("//")); ok {
		authority, tail, _ := bytes.Cut(afterSlashes, []byte("/"))
		if !validOpaqueAuthority(authority) {
			return false
		}
		path = tail
	}
	return validOpaqueOctets(path, uriSubDelimiters+":@/") &&
		validOpaqueOctets(query, uriSubDelimiters+":@/?")
}

func validOpaqueAuthority(authority []byte) bool {
	if user, host, ok := bytes.Cut(authority, []byte("@")); ok {
		if !validOpaqueOctets(user, uriSubDelimiters+":") {
			return false
		}
		authority = host
	}
	if literal, ok := bytes.CutPrefix(authority, []byte("[")); ok {
		host, suffix, closed := bytes.Cut(literal, []byte("]"))
		if !closed || !validOpaqueIPLiteral(host) {
			return false
		}
		if len(suffix) == 0 {
			return true
		}
		return suffix[0] == ':' && validOpaquePort(suffix[1:])
	}
	host, port, _ := bytes.Cut(authority, []byte(":"))
	return validOpaqueOctets(host, uriSubDelimiters) && validOpaquePort(port)
}

func validOpaqueIPLiteral(host []byte) bool {
	if len(host) > 0 && (host[0] == 'v' || host[0] == 'V') {
		version, address, ok := bytes.Cut(host[1:], []byte("."))
		if !ok || len(version) == 0 || len(address) == 0 || bytes.IndexByte(address, '%') >= 0 {
			return false
		}
		for _, b := range version {
			if !uriHex(b) {
				return false
			}
		}
		return validOpaqueOctets(address, uriSubDelimiters+":")
	}
	address, err := netip.ParseAddr(string(host))
	return err == nil && address.Is6() && address.Zone() == ""
}

func validOpaquePort(port []byte) bool {
	for _, b := range port {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}

func validOpaqueOctets(content []byte, extra string) bool {
	for i := 0; i < len(content); i++ {
		b := content[i]
		switch {
		case b == '%':
			if len(content)-i < 3 || !uriHex(content[i+1]) || !uriHex(content[i+2]) {
				return false
			}
			i += 2
		case uriAlphanum(b), strings.IndexByte("-._~", b) >= 0, strings.IndexByte(extra, b) >= 0:
		default:
			return false
		}
	}
	return true
}

func parseNameAddressValue(src []byte) (*uriValue, error) {
	var display, suffix []byte
	if src[0] == '"' {
		var err error
		display, suffix, err = parseQuotedURIName(src)
		if err != nil {
			return nil, err
		}
		suffix = bytes.TrimLeft(suffix, " \t")
	} else {
		open := bytes.IndexByte(src, '<')
		if open < 0 {
			return nil, errors.New("name-address is missing its opening bracket")
		}
		display = bytes.Trim(src[:open], " \t")
		for _, b := range display {
			if b != ' ' && b != '\t' && !uriAlphanum(b) && !uriTokenPunctuation(b) {
				return nil, errors.New("invalid unquoted name-address display name")
			}
		}
		suffix = src[open:]
	}
	if len(suffix) == 0 || suffix[0] != '<' {
		return nil, errors.New("name-address is missing its opening bracket")
	}
	childText, trailing, closed := bytes.Cut(suffix[1:], []byte(">"))
	if !closed || len(bytes.Trim(trailing, " \t")) != 0 || bytes.IndexByte(childText, '<') >= 0 {
		return nil, errors.New("invalid name-address brackets or trailing text")
	}
	child, err := parseBareURIValue(childText, false)
	if err != nil {
		return nil, err
	}
	return &uriValue{nameAddress: &nameAddressValue{display: slices.Clip(display), child: child}}, nil
}

func parseQuotedURIName(src []byte) (display, suffix []byte, err error) {
	for i := 1; i < len(src); i++ {
		switch b := src[i]; {
		case b == '"':
			display := src[1:i:i]
			if !utf8.Valid(display) {
				return nil, nil, errors.New("invalid UTF-8 in name-address display name")
			}
			return display, src[i+1:], nil
		case b == '\\':
			if len(src)-i < 2 || src[i+1] == '\r' || src[i+1] == '\n' || src[i+1] > 0x7f {
				return nil, nil, errors.New("invalid quoted pair in name-address")
			}
			i++
		case b < 0x20 && b != '\t', b == 0x7f:
			return nil, nil, errors.New("invalid control byte in name-address display name")
		}
	}
	return nil, nil, errors.New("unterminated name-address display name")
}

func (u *uriValue) scheme() string {
	if u == nil {
		return ""
	}
	switch {
	case u.sip != nil:
		if !u.sip.valid() {
			return ""
		}
		if u.sip.secure {
			return string(SchemeSIPS)
		}
		return string(SchemeSIP)
	case u.telephone != nil:
		return "tel"
	case u.opaque != nil:
		return string(u.opaque.scheme)
	case u.nameAddress != nil:
		return u.nameAddress.bareChild().scheme()
	default:
		return ""
	}
}

func (u *uriValue) underlying() *uriValue {
	if u != nil && u.nameAddress != nil {
		return u.nameAddress.bareChild()
	}
	return u
}

func (u *uriValue) clone() *uriValue {
	if u == nil {
		return nil
	}
	switch {
	case u.sip != nil:
		return &uriValue{sip: u.sip.Clone()}
	case u.telephone != nil:
		return &uriValue{telephone: u.telephone.clone()}
	case u.opaque != nil:
		return &uriValue{opaque: &opaqueURI{scheme: cloneURIBytes(u.opaque.scheme), content: cloneURIBytes(u.opaque.content)}}
	case u.nameAddress != nil:
		return &uriValue{nameAddress: &nameAddressValue{
			display: cloneURIBytes(u.nameAddress.display),
			child:   u.nameAddress.bareChild().clone(),
		}}
	default:
		return &uriValue{}
	}
}

func newNameAddressValue() *uriValue {
	return &uriValue{nameAddress: &nameAddressValue{}}
}

func (u *uriValue) setNameAddress(display []byte, child *uriValue) error {
	if u == nil || u.nameAddress == nil || !child.isBare() {
		return errors.New("setting a name-address requires a wrapper and a valid bare child")
	}
	quoted := append([]byte{'"'}, display...)
	quoted = append(quoted, '"')
	name, rest, err := parseQuotedURIName(quoted)
	if err != nil || len(rest) != 0 {
		return errors.New("invalid quoted display name for name-address")
	}
	u.nameAddress = &nameAddressValue{display: name, child: child.clone()}
	return nil
}

func (u *uriValue) assignNameAddress(source *uriValue) error {
	if u == nil || u.nameAddress == nil || source == nil || source.nameAddress == nil ||
		source.nameAddress.bareChild() == nil {
		return errors.New("name-address assignment requires a populated source and a wrapper destination")
	}
	u.nameAddress = source.clone().nameAddress
	return nil
}

func (u *uriValue) write(dst []byte, options SIPURIWriteOptions) (int, error) {
	if u == nil {
		return 0, errors.New("cannot write a missing URI")
	}
	switch {
	case u.sip != nil:
		return u.sip.WriteToBuffer(dst, options)
	case u.telephone != nil:
		return u.telephone.write(dst, options.ProtocolField != SIPURIUtility)
	case u.opaque != nil:
		if options.ProtocolField != SIPURIUtility && !validAbsoluteOpaqueContent(u.opaque.content) {
			return 0, errors.New("opaque content cannot be written as an absolute SIP URI")
		}
		writer := sipURIWriter{remaining: dst}
		writer.put(u.opaque.scheme)
		writer.put([]byte(":"))
		writer.put(u.opaque.content)
		if writer.short {
			return 0, io.ErrShortBuffer
		}
		return len(dst) - len(writer.remaining), nil
	case u.nameAddress != nil:
		return u.nameAddress.write(dst, options)
	default:
		return 0, errors.New("cannot write an invalid URI")
	}
}

func (u *nameAddressValue) write(dst []byte, options SIPURIWriteOptions) (int, error) {
	child := u.bareChild()
	if child == nil {
		return 0, errors.New("name-address requires a bare child URI")
	}
	if options.ProtocolField == SIPURIProtocolRequest ||
		(options.ProtocolField == SIPURIUtility && options.Context == SIPURIRequest) {
		return child.write(dst, options)
	}
	writer := sipURIWriter{remaining: dst}
	if len(u.display) != 0 {
		writer.put([]byte("\""))
		writer.put(u.display)
		writer.put([]byte("\" "))
	}
	writer.put([]byte("<"))
	if writer.short {
		return 0, io.ErrShortBuffer
	}
	n, err := child.write(writer.remaining, options)
	if err != nil {
		return 0, err
	}
	writer.remaining = writer.remaining[n:]
	writer.put([]byte(">"))
	if writer.short {
		return 0, io.ErrShortBuffer
	}
	return len(dst) - len(writer.remaining), nil
}

func (u *uriValue) match(other *uriValue, options SIPURIMatchOptions) bool {
	if u == nil || other == nil {
		return false
	}
	switch {
	case u.sip != nil && other.sip != nil:
		return u.sip.Match(other.sip, options)
	case u.telephone != nil && other.telephone != nil:
		return u.telephone.match(other.telephone)
	case u.opaque != nil && other.opaque != nil:
		if text.CompareFold(u.opaque.scheme, other.opaque.scheme) != 0 {
			return false
		}
		if options.Protocol {
			return bytes.Equal(u.opaque.content, other.opaque.content)
		}
		return text.CompareFold(u.opaque.content, other.opaque.content) == 0
	case u.nameAddress != nil && other.nameAddress != nil:
		return bytes.Equal(u.nameAddress.display, other.nameAddress.display) &&
			u.nameAddress.bareChild().match(other.nameAddress.bareChild(), options)
	default:
		return false
	}
}
