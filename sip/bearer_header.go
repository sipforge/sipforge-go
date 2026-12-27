package sip

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BearerField contains the decoded named values of a Bearer authentication
// field. Challenge fields can omit any of these values. Extension parameters
// remain in the original Header.Value.
type BearerField struct {
	Token, Username, Realm string
}

// Bearer returns the named Bearer values when the header is a recognized
// credential or challenge. Header.Type identifies its role.
func (h Header) Bearer() (BearerField, bool) {
	if h.bearer == nil {
		return BearerField{}, false
	}
	return *h.bearer, true
}

// NewBearerHeader constructs an independent Authorization or
// Proxy-Authorization header in the named-parameter compatibility profile.
// The token, username and realm must be nonempty UTF-8 without controls.
func NewBearerHeader(kind HeaderType, field BearerField) (Header, error) {
	if kind != HeaderAuthorization && kind != HeaderProxyAuthorization {
		return Header{}, errors.New("SIP Bearer construction needs an authorization field role")
	}
	if !field.complete() || !validBearerText(field.Token) || !validBearerText(field.Username) || !validBearerText(field.Realm) {
		return Header{}, errors.New("invalid SIP Bearer credential text")
	}
	owned := BearerField{
		Token:    strings.Clone(field.Token),
		Username: strings.Clone(field.Username),
		Realm:    strings.Clone(field.Realm),
	}
	value := appendAuthQuoted([]byte("Bearer token="), owned.Token)
	value = appendAuthQuoted(append(value, ", username="...), owned.Username)
	value = appendAuthQuoted(append(value, ", realm="...), owned.Realm)
	role := messageHeaderKind(kind)
	return Header{
		name:   []byte(digestHeaderName(role)),
		value:  slices.Clip(value),
		kind:   role,
		bearer: &owned,
	}, nil
}

func (f BearerField) complete() bool {
	return f.Token != "" && f.Username != "" && f.Realm != ""
}

func validBearerText(value string) bool {
	return utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}

// parseBearerField recognizes the named profile and leaves other wire forms
// opaque. The original row remains the source for extension serialization.
func parseBearerField(rest []byte, challenge bool) (BearerField, bool) {
	src := bytes.TrimLeft(rest, " \t")
	if len(src) == 0 {
		return BearerField{}, challenge
	}
	if len(src) == len(rest) {
		return BearerField{}, false
	}
	params := make(map[string]string)
	for {
		name, value, ok := splitAuthParameter(src)
		if !ok {
			return BearerField{}, false
		}
		key := strings.ToLower(string(name))
		if _, duplicate := params[key]; duplicate {
			return BearerField{}, false
		}
		decoded, suffix, quoted, ok := parseBearerParameterValue(value)
		if !ok {
			return BearerField{}, false
		}
		switch key {
		case "token", "username", "realm":
			if !validBearerText(decoded) || !challenge && !quoted {
				return BearerField{}, false
			}
		}
		params[key] = decoded
		src = bytes.TrimLeft(suffix, " \t")
		if len(src) == 0 {
			field := BearerField{Token: params["token"], Username: params["username"], Realm: params["realm"]}
			return field, challenge || field.complete()
		}
		if src[0] != ',' {
			return BearerField{}, false
		}
		src = bytes.TrimLeft(src[1:], " \t")
	}
}

func parseBearerParameterValue(src []byte) (value string, suffix []byte, quoted, ok bool) {
	if len(src) != 0 && src[0] == '"' {
		raw, rest, err := parseQuotedURIName(src)
		if err != nil {
			return "", nil, false, false
		}
		return unescapeAuthQuoted(raw), rest, true, true
	}
	token, rest := takeMessageMediaToken(src)
	return string(token), rest, false, len(token) != 0
}
