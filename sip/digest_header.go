package sip

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/internal/text"
)

// These authentication field types identify the role of recognized Digest
// and Bearer fields. Use Header.Digest or Header.Bearer to inspect the scheme.
const (
	HeaderWWWAuthenticate    HeaderType = HeaderType(messageHeaderWWWAuthenticate)    // Origin authentication challenge.
	HeaderProxyAuthenticate  HeaderType = HeaderType(messageHeaderProxyAuthenticate)  // Proxy authentication challenge.
	HeaderAuthorization      HeaderType = HeaderType(messageHeaderAuthorization)      // Origin authorization credentials.
	HeaderProxyAuthorization HeaderType = HeaderType(messageHeaderProxyAuthorization) // Proxy authorization credentials.
)

// DigestParameter describes one Digest field parameter. Value is the decoded
// text without surrounding quotes or quoted-pair escapes.
type DigestParameter struct {
	Name, Value string
	Quoted      bool
}

// DigestField holds the ordered parameters of a SIP Digest field.
type DigestField struct {
	params []DigestParameter
}

// Digest returns the typed Digest field. Header.Type identifies whether it
// carries a challenge or credentials and whether it is for an origin or proxy.
func (h Header) Digest() (DigestField, bool) {
	if h.digest == nil {
		return DigestField{}, false
	}
	return *h.digest, true
}

// Parameter returns the value of the parameter with the given ASCII
// case-insensitive name. Its boolean distinguishes a supplied empty value
// from an absent parameter.
func (f DigestField) Parameter(name string) (string, bool) {
	for _, param := range f.params {
		if text.CompareFold([]byte(param.Name), []byte(name)) == 0 {
			return param.Value, true
		}
	}
	return "", false
}

// Parameters returns an independent snapshot in field order.
func (f DigestField) Parameters() []DigestParameter { return slices.Clone(f.params) }

// QOPOptions returns the offered options, or the selected token for
// credentials. It returns nil when the field contains no qop parameter.
func (f DigestField) QOPOptions() []string {
	value, present := f.Parameter("qop")
	if !present {
		return nil
	}
	options := strings.Split(value, ",")
	for i := range options {
		options[i] = strings.Trim(options[i], " \t")
	}
	return options
}

// Stale returns the challenge's stale flag and whether it was supplied.
func (f DigestField) Stale() (bool, bool) {
	value, present := f.Parameter("stale")
	if !present {
		return false, false
	}
	switch {
	case strings.EqualFold(value, "true"):
		return true, true
	case strings.EqualFold(value, "false"):
		return false, true
	default:
		return false, false
	}
}

// NewDigestHeader constructs an independent field in one of the four Digest
// roles. Known parameters use their role's required quoting. Other parameters
// use the supplied Quoted flag. A field must contain at least one parameter.
func NewDigestHeader(kind HeaderType, params ...DigestParameter) (Header, error) {
	role := messageHeaderKind(kind)
	name := digestHeaderName(role)
	if name == "" || len(params) == 0 {
		return Header{}, errors.New("SIP Digest construction needs a field role and parameters")
	}
	owned := slices.Clone(params)
	value := []byte("Digest ")
	seen := make(map[string]struct{}, len(owned))
	for i := range owned {
		param := &owned[i]
		if !validMessageToken([]byte(param.Name)) {
			return Header{}, errors.New("invalid SIP Digest parameter name")
		}
		key := strings.ToLower(param.Name)
		if _, duplicate := seen[key]; duplicate {
			return Header{}, errors.New("repeated SIP Digest parameter")
		}
		seen[key] = struct{}{}
		if quoted, known := digestParameterQuoting(role, key); known {
			param.Quoted = quoted
		}
		if err := validateDigestParameter(role, key, *param); err != nil {
			return Header{}, err
		}
		if i != 0 {
			value = append(value, ", "...)
		}
		value = append(value, param.Name...)
		value = append(value, '=')
		if param.Quoted {
			value = appendAuthQuoted(value, param.Value)
		} else {
			value = append(value, param.Value...)
		}
	}
	field := &DigestField{params: owned}
	if err := validateDigestResponseLength(role, *field); err != nil {
		return Header{}, err
	}
	return Header{
		name: []byte(name), value: slices.Clip(value), kind: role,
		digest: field,
	}, nil
}

func digestHeaderName(kind messageHeaderKind) string {
	switch kind {
	case messageHeaderWWWAuthenticate:
		return "WWW-Authenticate"
	case messageHeaderProxyAuthenticate:
		return "Proxy-Authenticate"
	case messageHeaderAuthorization:
		return "Authorization"
	case messageHeaderProxyAuthorization:
		return "Proxy-Authorization"
	default:
		return ""
	}
}

func digestChallenge(kind messageHeaderKind) bool {
	return kind == messageHeaderWWWAuthenticate || kind == messageHeaderProxyAuthenticate
}

func parseDigestHeader(row *messageHeader) error {
	scheme, rest := takeMessageMediaToken(row.value)
	if text.CompareFold(scheme, []byte("Digest")) != 0 {
		if text.CompareFold(scheme, []byte("Bearer")) == 0 {
			if field, ok := parseBearerField(rest, digestChallenge(row.kind)); ok {
				row.bearer = &field
				return nil
			}
		}
		if !validMessageHeaderValue(row.value) {
			return errors.New("invalid SIP authentication field")
		}
		row.kind = messageHeaderGeneric
		return nil
	}
	src := bytes.TrimLeft(rest, " \t")
	if len(src) == 0 || len(src) == len(rest) {
		return errors.New("missing parameters in SIP Digest field")
	}
	var params []DigestParameter
	seen := make(map[string]struct{})
	for {
		param, suffix, err := parseDigestParameter(row.kind, src)
		if err != nil {
			return err
		}
		key := strings.ToLower(param.Name)
		if _, duplicate := seen[key]; duplicate {
			return errors.New("repeated SIP Digest parameter")
		}
		seen[key] = struct{}{}
		if err := validateDigestParameter(row.kind, key, param); err != nil {
			return err
		}
		params = append(params, param)
		src = bytes.TrimLeft(suffix, " \t")
		if len(src) == 0 {
			field := &DigestField{params: params}
			if err := validateDigestResponseLength(row.kind, *field); err != nil {
				return err
			}
			row.digest = field
			return nil
		}
		if src[0] != ',' {
			return errors.New("invalid SIP Digest parameter separator")
		}
		src = bytes.TrimLeft(src[1:], " \t")
	}
}

func parseDigestParameter(kind messageHeaderKind, src []byte) (DigestParameter, []byte, error) {
	name, rest, ok := splitAuthParameter(src)
	if !ok {
		return DigestParameter{}, nil, errors.New("invalid SIP Digest parameter")
	}
	if len(rest) != 0 && rest[0] == '"' {
		value, suffix, err := parseQuotedURIName(rest)
		if err != nil {
			return DigestParameter{}, nil, errors.New("invalid SIP Digest quoted parameter")
		}
		if !digestChallenge(kind) && text.CompareFold(name, []byte("response")) == 0 && bytes.ContainsRune(value, '\\') {
			return DigestParameter{}, nil, errors.New("invalid SIP Digest response text")
		}
		return DigestParameter{Name: string(name), Value: unescapeAuthQuoted(value), Quoted: true}, suffix, nil
	}
	value, suffix := takeMessageMediaToken(rest)
	if len(value) == 0 {
		return DigestParameter{}, nil, errors.New("invalid SIP Digest parameter token")
	}
	return DigestParameter{Name: string(name), Value: string(value)}, suffix, nil
}

func splitAuthParameter(src []byte) (name, value []byte, ok bool) {
	name, rest := takeMessageMediaToken(src)
	rest = bytes.TrimLeft(rest, " \t")
	if len(name) == 0 || len(rest) == 0 || rest[0] != '=' {
		return nil, nil, false
	}
	return name, bytes.TrimLeft(rest[1:], " \t"), true
}

func unescapeAuthQuoted(src []byte) string {
	if !bytes.ContainsRune(src, '\\') {
		return string(src)
	}
	var value strings.Builder
	value.Grow(len(src))
	for i := 0; i < len(src); i++ {
		if src[i] == '\\' {
			i++
		}
		value.WriteByte(src[i])
	}
	return value.String()
}

func appendAuthQuoted(dst []byte, value string) []byte {
	dst = append(dst, '"')
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b == '"' || b == '\\' || b < ' ' && b != '\t' || b == 0x7f {
			dst = append(dst, '\\')
		}
		dst = append(dst, b)
	}
	return append(dst, '"')
}

func digestParameterQuoting(kind messageHeaderKind, name string) (quoted, known bool) {
	switch name {
	case "realm", "nonce", "opaque":
		return true, true
	case "algorithm", "userhash":
		return false, true
	case "qop":
		return digestChallenge(kind), true
	}
	if digestChallenge(kind) {
		switch name {
		case "domain":
			return true, true
		case "stale", "charset":
			return false, true
		}
	} else {
		switch name {
		case "username", "uri", "response", "cnonce":
			return true, true
		case "username*", "nc":
			return false, true
		}
	}
	return false, false
}

func validateDigestParameter(kind messageHeaderKind, name string, p DigestParameter) error {
	if quoted, known := digestParameterQuoting(kind, name); known && quoted != p.Quoted {
		return errors.New("invalid SIP Digest parameter quoting")
	}
	value := p.Value
	if p.Quoted {
		if !utf8.ValidString(value) || strings.ContainsAny(value, "\r\n") {
			return errors.New("invalid SIP Digest quoted parameter")
		}
	} else if !validMessageToken([]byte(value)) {
		return errors.New("invalid SIP Digest parameter token")
	}
	switch {
	case name == "userhash" || name == "stale" && digestChallenge(kind):
		if !strings.EqualFold(value, "true") && !strings.EqualFold(value, "false") {
			return errors.New("invalid SIP Digest boolean parameter")
		}
	case name == "qop" && digestChallenge(kind):
		for option := range strings.SplitSeq(value, ",") {
			if !validMessageToken([]byte(strings.Trim(option, " \t"))) {
				return errors.New("invalid SIP Digest qop offer")
			}
		}
	case name == "nc" && !digestChallenge(kind):
		if len(value) != 8 || !validDigestHex(value) {
			return errors.New("invalid SIP Digest nonce count")
		}
	case name == "response" && !digestChallenge(kind):
		if !validDigestHex(value) {
			return errors.New("invalid SIP Digest response text")
		}
	}
	return nil
}

// Algorithm and response may appear in either order. The empty initial
// response has no digest length to check. Leave unknown algorithms to policy.
func validateDigestResponseLength(kind messageHeaderKind, field DigestField) error {
	if digestChallenge(kind) {
		return nil
	}
	response, _ := field.Parameter("response")
	if response == "" {
		return nil
	}
	algorithm, _ := field.Parameter("algorithm")
	var size int
	switch strings.ToLower(algorithm) {
	case "", "md5", "md5-sess", "akav1-md5", "akav2-md5":
		size = 32
	case "sha-256", "sha-256-sess", "sha-512-256", "sha-512-256-sess":
		size = 64
	default:
		if len(response) >= 32 && len(response)%2 == 0 {
			return nil
		}
	}
	if len(response) != size {
		return errors.New("invalid SIP Digest response length")
	}
	return nil
}

func validDigestHex(value string) bool {
	for i := 0; i < len(value); i++ {
		b := value[i]
		if (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return false
		}
	}
	return true
}
