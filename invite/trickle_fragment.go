package invite

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	maxTrickleFragmentBytes = 64 << 10
	defaultTrickleMediaLine = "audio 9 RTP/AVP 0"
)

// ErrInvalidTrickleFragment identifies malformed or oversized Trickle ICE SDP
// fragments.
var ErrInvalidTrickleFragment = errors.New("invalid Trickle ICE SDP fragment")

// TrickleFragment represents an application/trickle-ice-sdpfrag entity.
// Credentials contains the explicitly present session-level defaults. A
// session-level EndOfCandidates applies to media in the indicated generation.
type TrickleFragment struct {
	Credentials     ICECredentials
	Media           []TrickleMediaFragment
	EndOfCandidates bool
}

// TrickleMediaFragment identifies an existing media section by MID. MediaLine
// excludes the "m=" prefix and has no offer/answer semantics. On marshal, an
// empty MediaLine selects the RFC default. Credentials contains only explicit
// media-level overrides. Candidates excludes the "a=candidate:" prefix.
type TrickleMediaFragment struct {
	MID             string
	MediaLine       string
	Credentials     ICECredentials
	Candidates      []string
	EndOfCandidates bool
}

// ParseTrickleFragment reads one complete CRLF-delimited fragment and returns
// an owned result. Keep body stable through the call. Extension attributes
// outside the candidate, credential, MID and completion fields are ignored.
// The parser does not resolve or contact any candidate address.
func ParseTrickleFragment(body []byte) (TrickleFragment, error) {
	if len(body) > maxTrickleFragmentBytes {
		return TrickleFragment{}, fmt.Errorf("%w: body exceeds %d bytes", ErrInvalidTrickleFragment, maxTrickleFragmentBytes)
	}
	var fragment TrickleFragment
	var media *TrickleMediaFragment
	for number := 1; len(body) > 0; number++ {
		line, remaining, found := bytes.Cut(body, []byte("\r\n"))
		if !found || len(line) < 3 || line[1] != '=' || bytes.ContainsAny(line, "\x00\r\n") {
			return TrickleFragment{}, fmt.Errorf("%w: malformed line %d", ErrInvalidTrickleFragment, number)
		}
		body = remaining
		switch line[0] {
		case 'm':
			if !validTrickleMediaLine(line[2:]) {
				return TrickleFragment{}, fmt.Errorf("%w: invalid pseudo media on line %d", ErrInvalidTrickleFragment, number)
			}
			fragment.Media = append(fragment.Media, TrickleMediaFragment{MediaLine: string(line[2:])})
			media = &fragment.Media[len(fragment.Media)-1]
		case 'a':
			if err := fragment.parseAttribute(media, line[2:]); err != nil {
				return TrickleFragment{}, fmt.Errorf("parse Trickle ICE SDP fragment line %d: %w", number, err)
			}
		default:
			return TrickleFragment{}, fmt.Errorf("%w: unexpected SDP field on line %d", ErrInvalidTrickleFragment, number)
		}
	}
	if err := fragment.validateScopes(256); err != nil {
		return TrickleFragment{}, err
	}
	return fragment, nil
}

func (f *TrickleFragment) parseAttribute(media *TrickleMediaFragment, attribute []byte) error {
	key, value, hasValue := bytes.Cut(attribute, []byte(":"))
	if !validSDPToken(key) || hasValue && len(value) == 0 {
		return fmt.Errorf("%w: malformed SDP attribute", ErrInvalidTrickleFragment)
	}
	credentials, complete := &f.Credentials, &f.EndOfCandidates
	if media != nil {
		credentials, complete = &media.Credentials, &media.EndOfCandidates
	}
	switch strings.ToLower(string(key)) {
	case iceUfragAttribute:
		return parseTrickleCredential(&credentials.UsernameFragment, value, 4)
	case icePasswordAttribute:
		return parseTrickleCredential(&credentials.Password, value, 22)
	case sdp.AttrKeyMID:
		if media == nil || media.MID != "" || !validSDPToken(value) {
			return fmt.Errorf("%w: missing, repeated or invalid media identity", ErrInvalidTrickleFragment)
		}
		media.MID = string(value)
	case sdp.AttrKeyCandidate:
		if media == nil || media.MID == "" {
			return fmt.Errorf("%w: candidate lacks a preceding media identity", ErrInvalidTrickleFragment)
		}
		candidate := string(value)
		if _, err := trickleCandidateKey(candidate); err != nil {
			return err
		}
		media.Candidates = append(media.Candidates, candidate)
	case sdp.AttrKeyEndOfCandidates:
		if string(key) != sdp.AttrKeyEndOfCandidates {
			return nil
		}
		if hasValue || media != nil && media.MID == "" {
			return fmt.Errorf("%w: invalid end-of-candidates property", ErrInvalidTrickleFragment)
		}
		*complete = true
	}
	return nil
}

func parseTrickleCredential(field *string, value []byte, minimum int) error {
	if *field != "" || !validICECredential(string(value), minimum, 256) {
		return fmt.Errorf("%w: repeated or invalid ICE credential", ErrInvalidTrickleFragment)
	}
	*field = string(value)
	return nil
}

// Marshal writes one owned CRLF-delimited fragment. Keep f and its slices
// stable through the call. The candidate order and explicit credential
// scopes are preserved. Each section's MID precedes its candidate list.
func (f TrickleFragment) Marshal() ([]byte, error) {
	// Each section needs a pseudo media line and at least a nonempty MID.
	if len(f.Media) > maxTrickleFragmentBytes/len("m=a 0 t f\r\na=mid:x\r\n") {
		return nil, fmt.Errorf("%w: too many media sections", ErrInvalidTrickleFragment)
	}
	if err := f.validateScopes(32); err != nil {
		return nil, err
	}
	var wire trickleFragmentWire
	wire.appendCredentials(f.Credentials)
	if f.EndOfCandidates {
		wire.append("a=end-of-candidates", "")
	}
	for _, medium := range f.Media {
		pseudo := cmp.Or(medium.MediaLine, defaultTrickleMediaLine)
		if len(pseudo) > maxTrickleFragmentBytes || !validTrickleMediaLine([]byte(pseudo)) {
			return nil, fmt.Errorf("%w: invalid pseudo media line", ErrInvalidTrickleFragment)
		}
		wire.append("m=", pseudo)
		wire.appendCredentials(medium.Credentials)
		wire.append("a=mid:", medium.MID)
		for _, raw := range medium.Candidates {
			if wire.err != nil {
				return nil, wire.err
			}
			if _, err := trickleCandidateKey(raw); err != nil {
				return nil, err
			}
			wire.append("a=candidate:", raw)
		}
		if medium.EndOfCandidates {
			wire.append("a=end-of-candidates", "")
		}
		if wire.err != nil {
			return nil, wire.err
		}
	}
	return wire.body, wire.err
}

func validTrickleMediaLine(line []byte) bool {
	for _, char := range line {
		if char < ' ' || char > '~' {
			return false
		}
	}
	return validSDPMedia(line)
}

func (f TrickleFragment) validateScopes(ufragLimit int) error {
	if !validTrickleCredentials(f.Credentials, ufragLimit) ||
		len(f.Media) == 0 && !completeTrickleCredentials(f.Credentials) {
		return fmt.Errorf("%w: missing or invalid session credentials", ErrInvalidTrickleFragment)
	}
	mids := make(map[string]struct{}, len(f.Media))
	for i, medium := range f.Media {
		if !validTrickleCredentials(medium.Credentials, ufragLimit) ||
			!completeTrickleCredentials(effectiveTrickleCredentials(f.Credentials, medium.Credentials)) {
			return fmt.Errorf("%w: missing or invalid credentials at media position %d", ErrInvalidTrickleFragment, i+1)
		}
		if len(medium.MID) > maxTrickleFragmentBytes || !validSDPToken([]byte(medium.MID)) {
			return fmt.Errorf("%w: missing or invalid MID at media position %d", ErrInvalidTrickleFragment, i+1)
		}
		if _, used := mids[medium.MID]; used {
			return fmt.Errorf("%w: duplicate MID at media position %d", ErrInvalidTrickleFragment, i+1)
		}
		mids[medium.MID] = struct{}{}
	}
	return nil
}

func effectiveTrickleCredentials(defaults, override ICECredentials) ICECredentials {
	return ICECredentials{
		UsernameFragment: cmp.Or(override.UsernameFragment, defaults.UsernameFragment),
		Password:         cmp.Or(override.Password, defaults.Password),
	}
}

func completeTrickleCredentials(credentials ICECredentials) bool {
	return credentials.UsernameFragment != "" && credentials.Password != ""
}

func validTrickleCredentials(credentials ICECredentials, ufragLimit int) bool {
	return (credentials.UsernameFragment == "" || validICECredential(credentials.UsernameFragment, 4, ufragLimit)) &&
		(credentials.Password == "" || validICECredential(credentials.Password, 22, 256))
}

type trickleFragmentWire struct {
	body []byte
	err  error
}

func (w *trickleFragmentWire) append(prefix, value string) {
	if w.err != nil {
		return
	}
	if len(value) > maxTrickleFragmentBytes-len(w.body)-len(prefix)-len("\r\n") {
		w.err = fmt.Errorf("%w: body exceeds %d bytes", ErrInvalidTrickleFragment, maxTrickleFragmentBytes)
		return
	}
	w.body = append(w.body, prefix...)
	w.body = append(w.body, value...)
	w.body = append(w.body, "\r\n"...)
}

func (w *trickleFragmentWire) appendCredentials(credentials ICECredentials) {
	if credentials.UsernameFragment != "" {
		w.append("a=ice-ufrag:", credentials.UsernameFragment)
	}
	if credentials.Password != "" {
		w.append("a=ice-pwd:", credentials.Password)
	}
}

// Candidate identity intentionally omits foundation, priority, type and
// extensions. RFC 8840 uses the transport address and component for deduplication.
type trickleCandidateIdentity struct {
	address   string
	transport string
	port      uint16
	component uint16
}

func trickleCandidateKey(raw string) (trickleCandidateIdentity, error) {
	invalid := func() (trickleCandidateIdentity, error) {
		return trickleCandidateIdentity{}, fmt.Errorf("%w: malformed candidate", ErrInvalidTrickleFragment)
	}
	if len(raw) > maxTrickleFragmentBytes {
		return invalid()
	}
	fields := strings.SplitN(raw, " ", 9)
	if len(fields) < 8 || !validICECredential(fields[0], 1, 32) ||
		!validTrickleSIPToken(fields[2]) || !strings.EqualFold(fields[6], "typ") || !validTrickleSIPToken(fields[7]) {
		return invalid()
	}
	component, componentOK := parseTrickleNumber(fields[1], 3, 16)
	priority, priorityOK := parseTrickleNumber(fields[3], 10, 31)
	port, portErr := strconv.ParseUint(fields[5], 10, 16)
	address, addressOK := normalizeTrickleAddress(fields[4])
	if !componentOK || component == 0 || component > 256 || !priorityOK || priority == 0 ||
		portErr != nil || port == 0 || !addressOK {
		return invalid()
	}
	if len(fields) == 9 && !validTrickleCandidateExtensions(fields[8]) {
		return invalid()
	}
	return trickleCandidateIdentity{
		address: address, transport: strings.Clone(strings.ToLower(fields[2])),
		port: uint16(port), component: uint16(component),
	}, nil
}

func validTrickleCandidateExtensions(fields string) bool {
	for {
		name, afterName, hasValue := strings.Cut(fields, " ")
		value, remaining, more := strings.Cut(afterName, " ")
		if !hasValue || !validTrickleSIPToken(name) || !validTrickleExtensionValue(value) {
			return false
		}
		switch {
		case strings.EqualFold(name, "raddr"):
			if _, ok := normalizeTrickleAddress(value); !ok {
				return false
			}
		case strings.EqualFold(name, "rport"):
			if _, err := strconv.ParseUint(value, 10, 16); err != nil {
				return false
			}
		}
		if !more {
			return true
		}
		fields = remaining
	}
}

func parseTrickleNumber(value string, digits, bits int) (uint64, bool) {
	if len(value) == 0 || len(value) > digits {
		return 0, false
	}
	n, err := strconv.ParseUint(value, 10, bits)
	return n, err == nil
}

func validTrickleSIPToken(value string) bool {
	_, err := sip.BorrowMethod([]byte(value))
	return err == nil
}

func validTrickleExtensionValue(value string) bool {
	for i := range len(value) {
		if value[i] < '!' || value[i] > '~' {
			return false
		}
	}
	return true
}

func normalizeTrickleAddress(value string) (string, bool) {
	if len(value) > 254 {
		return "", false
	}
	if address, err := netip.ParseAddr(value); err == nil && address.Zone() == "" {
		return address.Unmap().String(), true
	}
	// Signaling can carry FQDN extensions such as mDNS without resolving
	// them. The external ICE agent decides which addresses it supports.
	name := strings.TrimSuffix(value, ".")
	if len(name) > 253 || !strings.Contains(name, ".") {
		return "", false
	}
	var lastHasLetter bool
	for label := range strings.SplitSeq(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		lastHasLetter = false
		for i := range len(label) {
			switch char := label[i]; {
			case 'a' <= char && char <= 'z', 'A' <= char && char <= 'Z':
				lastHasLetter = true
			case '0' <= char && char <= '9', char == '-':
			default:
				return "", false
			}
		}
	}
	if !lastHasLetter {
		return "", false
	}
	return strings.Clone(strings.ToLower(name)), true
}
