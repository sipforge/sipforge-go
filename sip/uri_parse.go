package sip

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"

	"github.com/sipforge/sipforge-go/internal/text"
)

type sipURI struct {
	secure      bool
	user        uriComponent
	password    uriComponent
	host        uriHost
	port        uint16
	portPresent bool
	parameters  []uriPair
	headers     []uriPair
	ttl         uint8
	ttlPresent  bool
}

type uriComponent struct {
	raw   []byte
	value []byte
}

type uriHost struct {
	text []byte
	ip   netip.Addr
}

type uriPair struct {
	name     uriComponent
	value    uriComponent
	hasValue bool
}

const (
	uriUnreservedMarks = "-_.!~*'()"
	uriUserExtra       = "&=+$,;?/"
	uriPasswordExtra   = "&=+$,"
	uriParameterExtra  = "[]/:&+$"
	uriHeaderExtra     = "[]/?:+$"
)

// parseSIPURI borrows unchanged data from src. Keep src stable while using
// the result. fromTo selects the bare address profile, with no URI suffix.
func parseSIPURI(src []byte, fromTo bool) (*sipURI, error) {
	uri, err := parseSIPURIValue(src, fromTo)
	if err != nil {
		return nil, err
	}
	return &uri, nil
}

// parseSIPURIValue lets callers store the parsed metadata inline.
func parseSIPURIValue(src []byte, fromTo bool) (sipURI, error) {
	scheme, body, found := bytes.Cut(src, []byte(":"))
	if !found {
		return sipURI{}, errors.New("SIP URI scheme delimiter is missing")
	}
	var uri sipURI
	switch {
	case text.CompareFold(scheme, []byte("sip")) == 0:
	case text.CompareFold(scheme, []byte("sips")) == 0:
		uri.secure = true
	default:
		return sipURI{}, errors.New("invalid SIP URI scheme")
	}

	// User information may include semicolon and question mark. The raw
	// at-sign has no other role in a SIP URI.
	if userinfo, remainder, present := bytes.Cut(body, []byte("@")); present {
		user, password, hasPassword := bytes.Cut(userinfo, []byte(":"))
		if len(user) == 0 {
			return sipURI{}, errors.New("SIP URI user is empty")
		}
		var err error
		uri.user, err = parseURIComponent(user, uriUserExtra)
		if err != nil {
			return sipURI{}, fmt.Errorf("SIP URI user: %w", err)
		}
		if hasPassword {
			uri.password, err = parseURIComponent(password, uriPasswordExtra)
			if err != nil {
				return sipURI{}, fmt.Errorf("SIP URI password: %w", err)
			}
		}
		body = remainder
	}

	end := bytes.IndexAny(body, ";?")
	if end < 0 {
		end = len(body)
	}
	if err := uri.parseHostPort(body[:end]); err != nil {
		return sipURI{}, err
	}
	suffix := body[end:]
	if fromTo && len(suffix) > 0 {
		return sipURI{}, errors.New("bare From or To URI has an unexpected suffix")
	}
	parameters, headers, hasHeaders := bytes.Cut(suffix, []byte("?"))
	if len(parameters) > 0 {
		if err := uri.parseParameters(parameters[1:]); err != nil {
			return sipURI{}, err
		}
	}
	if hasHeaders {
		for raw := range bytes.SplitSeq(headers, []byte("&")) {
			pair, err := parseURIPair(raw, true)
			if err != nil {
				return sipURI{}, fmt.Errorf("SIP URI header: %w", err)
			}
			uri.headers = append(uri.headers, pair)
		}
	}
	return uri, nil
}

func (uri *sipURI) parseHostPort(src []byte) error {
	var host, port []byte
	if len(src) > 0 && src[0] == '[' {
		closing := bytes.IndexByte(src, ']')
		if closing < 0 {
			return errors.New("SIP URI IPv6 host is missing its closing bracket")
		}
		host = src[:closing+1]
		suffix := src[closing+1:]
		if len(suffix) > 0 {
			if suffix[0] != ':' {
				return errors.New("unexpected data after SIP URI IPv6 host")
			}
			uri.portPresent = true
			port = suffix[1:]
		}
	} else {
		host, port, uri.portPresent = bytes.Cut(src, []byte(":"))
	}
	var err error
	uri.host, err = parseURIHost(host)
	if err != nil {
		return err
	}
	if uri.portPresent {
		n, ok := parseURIUint(port, math.MaxUint16)
		if !ok {
			return errors.New("invalid SIP URI port")
		}
		uri.port = uint16(n)
	}
	return nil
}

func parseURIHost(src []byte) (uriHost, error) {
	if len(src) == 0 {
		return uriHost{}, errors.New("SIP URI host is empty")
	}
	if src[0] == '[' {
		if src[len(src)-1] != ']' {
			return uriHost{}, errors.New("malformed SIP URI IPv6 host")
		}
		literal := src[1 : len(src)-1]
		if bytes.IndexByte(literal, '%') >= 0 {
			return uriHost{}, errors.New("SIP URI IPv6 literal must be unscoped")
		}
		ip, err := netip.ParseAddr(string(literal))
		if err != nil || !ip.Is6() {
			return uriHost{}, errors.New("invalid SIP URI IPv6 literal")
		}
		return uriHost{text: slices.Clip(literal), ip: ip}, nil
	}
	if validURIHostname(src) {
		return uriHost{text: slices.Clip(src)}, nil
	}
	ip, err := netip.ParseAddr(string(src))
	if err != nil || !ip.Is4() {
		return uriHost{}, errors.New("invalid SIP URI hostname or IPv4 literal")
	}
	return uriHost{text: slices.Clip(src), ip: ip}, nil
}

func validURIHostname(src []byte) bool {
	src, _ = bytes.CutSuffix(src, []byte("."))
	for {
		label, rest, more := bytes.Cut(src, []byte("."))
		if len(label) == 0 || !uriAlphanum(label[0]) || !uriAlphanum(label[len(label)-1]) {
			return false
		}
		for i := 1; i < len(label)-1; i++ {
			if label[i] != '-' && !uriAlphanum(label[i]) {
				return false
			}
		}
		if !more {
			return uriAlpha(label[0])
		}
		src = rest
	}
}

func (uri *sipURI) parseParameters(src []byte) error {
	for raw := range bytes.SplitSeq(src, []byte(";")) {
		pair, err := parseURIPair(raw, false)
		if err != nil {
			return fmt.Errorf("SIP URI parameter: %w", err)
		}
		if text.CompareFold(pair.name.value, []byte("ttl")) == 0 {
			ttl := pair.value.value
			if len(ttl) > 3 {
				return errors.New("invalid SIP URI TTL")
			}
			n, ok := parseURIUint(ttl, math.MaxUint8)
			if !ok {
				return errors.New("invalid SIP URI TTL")
			}
			// Retain repeated pairs in input order for utility use, with
			// the first TTL supplying the derived value.
			if !uri.ttlPresent {
				uri.ttl = uint8(n)
				uri.ttlPresent = true
			}
		}
		uri.parameters = append(uri.parameters, pair)
	}
	return nil
}

func parseURIPair(raw []byte, header bool) (uriPair, error) {
	name, value, hasValue := bytes.Cut(raw, []byte("="))
	if len(name) == 0 {
		return uriPair{}, errors.New("name is empty")
	}
	extra := uriParameterExtra
	if header {
		if !hasValue {
			return uriPair{}, errors.New("value delimiter is missing")
		}
		extra = uriHeaderExtra
	} else if hasValue && len(value) == 0 {
		return uriPair{}, errors.New("explicit parameter value is empty")
	}
	pair := uriPair{hasValue: hasValue}
	var err error
	pair.name, err = parseURIComponent(name, extra)
	if err != nil {
		return uriPair{}, fmt.Errorf("name: %w", err)
	}
	if hasValue {
		pair.value, err = parseURIComponent(value, extra)
		if err != nil {
			return uriPair{}, fmt.Errorf("value: %w", err)
		}
	}
	return pair, nil
}

func parseURIComponent(raw []byte, extra string) (uriComponent, error) {
	escaped := false
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		switch {
		case b == '%':
			if len(raw)-i < 3 || !uriHex(raw[i+1]) || !uriHex(raw[i+2]) {
				return uriComponent{}, errors.New("malformed percent escape")
			}
			escaped = true
			i += 2
		case uriAlphanum(b), strings.IndexByte(uriUnreservedMarks, b) >= 0, strings.IndexByte(extra, b) >= 0:
		default:
			return uriComponent{}, errors.New("byte outside the URI component alphabet")
		}
	}
	raw = slices.Clip(raw)
	value := raw
	if escaped {
		value = text.UnescapePercent(raw)
	}
	return uriComponent{raw: raw, value: value}, nil
}

func parseURIUint(src []byte, limit uint64) (uint64, bool) {
	if len(src) == 0 || !uriDigit(src[0]) {
		return 0, false
	}
	n, end, err := text.ParseUintPrefix(src)
	return n, err == nil && end == len(src) && n <= limit
}

func uriAlpha(b byte) bool {
	return ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

func uriDigit(b byte) bool {
	return '0' <= b && b <= '9'
}

func uriAlphanum(b byte) bool {
	return uriAlpha(b) || uriDigit(b)
}

func uriHex(b byte) bool {
	return uriDigit(b) || ('a' <= b && b <= 'f') || ('A' <= b && b <= 'F')
}
