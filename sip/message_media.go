package sip

import (
	"bytes"
	"errors"
	"slices"
)

type messageMediaType struct {
	major, subtype []byte
	parameters     []messageMediaParameter
}

type messageMediaParameter struct {
	name, value []byte
}

type mediaTypeSyntax uint8

const (
	sipMediaSyntax mediaTypeSyntax = iota
	mimeMediaSyntax
)

// parseMessageMediaType reads an already unfolded Content-Type value. The
// parameter slice preserves encounter order and borrows unescaped tokens.
func parseMessageMediaType(src []byte) (messageMediaType, error) {
	var media messageMediaType
	if err := parseMessageMediaTypeInto(src, &media, nil); err != nil {
		return messageMediaType{}, err
	}
	return media, nil
}

// parseMessageMediaTypeInto optionally retains parameter wire spellings
// alongside their decoded values. Reusing the slices keeps metadata local to
// the caller's parsing scratch.
func parseMessageMediaTypeInto(src []byte, media *messageMediaType, rawParams *[]routingParameter) error {
	return sipMediaSyntax.parseInto(src, media, rawParams)
}

func parseMultipartMediaType(src []byte) (messageMediaType, error) {
	var media messageMediaType
	if err := mimeMediaSyntax.parseInto(src, &media, nil); err != nil {
		return messageMediaType{}, err
	}
	return media, nil
}

func (syntax mediaTypeSyntax) parseInto(src []byte, media *messageMediaType, rawParams *[]routingParameter) error {
	clear(media.parameters)
	*media = messageMediaType{parameters: media.parameters[:0]}
	if rawParams != nil {
		clear(*rawParams)
		*rawParams = (*rawParams)[:0]
	}
	major, rest := syntax.takeToken(bytes.TrimLeft(src, " \t"))
	rest = bytes.TrimLeft(rest, " \t")
	if len(major) == 0 || len(rest) == 0 || rest[0] != '/' {
		return syntax.newError("invalid SIP media type", "invalid MIME media type")
	}
	subtype, rest := syntax.takeToken(bytes.TrimLeft(rest[1:], " \t"))
	if len(subtype) == 0 {
		return syntax.newError("missing SIP media subtype", "missing MIME media subtype")
	}
	media.major, media.subtype = major, subtype
	for rest = bytes.TrimLeft(rest, " \t"); len(rest) != 0; rest = bytes.TrimLeft(rest, " \t") {
		if rest[0] != ';' {
			return syntax.newError("unexpected data after SIP media type", "unexpected data after MIME media type")
		}
		name, afterName := syntax.takeToken(bytes.TrimLeft(rest[1:], " \t"))
		afterName = bytes.TrimLeft(afterName, " \t")
		if len(name) == 0 || len(afterName) == 0 || afterName[0] != '=' {
			return syntax.newError("invalid SIP media parameter name", "invalid MIME media parameter name")
		}
		start := bytes.TrimLeft(afterName[1:], " \t")
		value, afterValue, err := syntax.takeValue(start)
		if err != nil {
			return err
		}
		media.parameters = append(media.parameters, messageMediaParameter{name: name, value: value})
		if rawParams != nil {
			raw := slices.Clip(start[:len(start)-len(afterValue)])
			*rawParams = append(*rawParams, routingParameter{name: name, value: raw, hasValue: true})
		}
		rest = afterValue
	}
	return nil
}

func (syntax mediaTypeSyntax) newError(sipMessage, mimeMessage string) error {
	if syntax == mimeMediaSyntax {
		return errors.New(mimeMessage)
	}
	return errors.New(sipMessage)
}

func (syntax mediaTypeSyntax) takeToken(src []byte) (token, rest []byte) {
	if syntax == mimeMediaSyntax {
		return takeMultipartMediaToken(src)
	}
	return takeMessageMediaToken(src)
}

func takeMessageMediaToken(src []byte) (token, rest []byte) {
	i := 0
	for i < len(src) && messageTokenByte(src[i]) {
		i++
	}
	return src[:i:i], src[i:]
}

func takeMultipartMediaToken(src []byte) (token, rest []byte) {
	i := 0
	for i < len(src) && multipartMediaTokenByte(src[i]) {
		i++
	}
	return src[:i:i], src[i:]
}

func validMultipartMediaToken(src []byte) bool {
	token, rest := takeMultipartMediaToken(src)
	return len(token) != 0 && len(rest) == 0
}

func multipartMediaTokenByte(b byte) bool {
	// RFC 2045 section 5.1 excludes spaces, controls and tspecials.
	if b < '!' || b > '~' {
		return false
	}
	switch b {
	case '(', ')', '<', '>', '@', ',', ';', ':', '\\', '"', '/', '[', ']', '?', '=':
		return false
	default:
		return true
	}
}

func (syntax mediaTypeSyntax) takeValue(src []byte) (value, rest []byte, err error) {
	if len(src) > 0 && src[0] == '"' {
		raw, rest, err := parseQuotedURIName(src)
		if err != nil {
			return nil, nil, syntax.newError("invalid quoted SIP media parameter value", "invalid quoted MIME media parameter value")
		}
		if syntax == mimeMediaSyntax {
			for _, b := range raw {
				if b > 0x7f {
					return nil, nil, errors.New("non-ASCII quoted MIME media parameter value")
				}
			}
		}
		return unquoteMessageMediaValue(raw), rest, nil
	}
	value, rest = syntax.takeToken(src)
	if len(value) == 0 {
		return nil, nil, syntax.newError("missing SIP media parameter value", "missing MIME media parameter value")
	}
	return value, rest, nil
}

func unquoteMessageMediaValue(raw []byte) []byte {
	firstPair := bytes.IndexByte(raw, '\\')
	if firstPair < 0 {
		return raw
	}
	// The quoted-string parser has already validated each pair.
	decoded := make([]byte, firstPair, len(raw)-1)
	copy(decoded, raw[:firstPair])
	for i := firstPair; i < len(raw); i++ {
		if raw[i] == '\\' {
			i++
		}
		decoded = append(decoded, raw[i])
	}
	return slices.Clip(decoded)
}

func (m messageMediaType) clone() messageMediaType {
	m.major = bytes.Clone(m.major)
	m.subtype = bytes.Clone(m.subtype)
	m.parameters = slices.Clone(m.parameters)
	for i := range m.parameters {
		m.parameters[i].name = bytes.Clone(m.parameters[i].name)
		m.parameters[i].value = bytes.Clone(m.parameters[i].value)
	}
	return m
}
