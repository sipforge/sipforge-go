package sip

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/internal/text"
)

const entityListLimit = 32

func parseEntityNumber(kind messageHeaderKind, src []byte) (uint64, error) {
	var limit uint64
	switch kind {
	case messageHeaderMaxForwards:
		limit = math.MaxUint8
	case messageHeaderExpires, messageHeaderMinExpires:
		limit = math.MaxUint32
	case messageHeaderContentLength:
		limit = math.MaxUint64
	default:
		return 0, errors.New("unsupported SIP numeric field")
	}
	src = bytes.Trim(src, " \t")
	n, consumed, err := text.ParseUintPrefix(src)
	if consumed != len(src) || err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, errors.New("invalid unsigned decimal SIP field value")
	}
	if err != nil || n > limit {
		return 0, strconv.ErrRange
	}
	return n, nil
}

func parseEntityList(kind messageHeaderKind, src []byte, dst *[][]byte) error {
	clear(*dst)
	*dst = (*dst)[:0]
	src = bytes.Trim(src, " \t")
	if len(src) == 0 {
		return validateEntityListCount(kind, 0)
	}
	for {
		entry, rest, more := splitRoutingHeaderItem(src)
		entry = bytes.Trim(entry, " \t")
		if err := validateEntityListEntry(kind, entry, false); err != nil {
			clear(*dst)
			*dst = (*dst)[:0]
			return err
		}
		if len(*dst) < entityListLimit || kind == messageHeaderAllowEvents {
			*dst = append(*dst, slices.Clip(entry))
		}
		if !more {
			return nil
		}
		src = rest
	}
}

func validateEntityListCount(kind messageHeaderKind, n int) error {
	if n == 0 && (kind == messageHeaderRequire || kind == messageHeaderUnsupported) {
		return errors.New("SIP option tag list requires at least one entry")
	}
	if n == 0 && kind == messageHeaderAllowEvents {
		return errors.New("SIP Allow-Events requires at least one entry")
	}
	return nil
}

func validateEntityListEntry(kind messageHeaderKind, entry []byte, wire bool) error {
	if kind == messageHeaderAccept {
		return validateAcceptRange(entry, wire)
	}
	if kind == messageHeaderAllowEvents {
		if !validEventName(entry) {
			return errors.New("invalid SIP event name")
		}
		return nil
	}
	if !validMessageToken(entry) {
		return errors.New("invalid SIP list token")
	}
	return nil
}

func validateAcceptRange(src []byte, wire bool) error {
	major, rest := takeMessageMediaToken(src)
	rest = bytes.TrimLeft(rest, " \t")
	if len(major) == 0 || len(rest) == 0 || rest[0] != '/' {
		return errors.New("invalid SIP Accept media range")
	}
	subtype, rest := takeMessageMediaToken(bytes.TrimLeft(rest[1:], " \t"))
	if len(subtype) == 0 || bytes.Equal(major, []byte("*")) && !bytes.Equal(subtype, []byte("*")) {
		return errors.New("invalid SIP Accept media subtype")
	}

	var space [4]routingParameter
	params := space[:0]
	if err := parseRoutingParametersInto(rest, &params); err != nil {
		return err
	}
	for _, param := range params {
		if text.CompareFold(param.name, []byte("q")) == 0 {
			if _, ok := parseContactPreference(param.value); !param.hasValue || !ok {
				return errors.New("invalid SIP Accept preference")
			}
		}
		if err := validateEntityGenericParameter(param); err != nil {
			return err
		}
	}
	if wire {
		return validateRoutingParameters(params)
	}
	return nil
}

func validateEntityGenericParameter(param routingParameter) error {
	// The shared scanner permits a bare IPv6 address for Via received.
	// Other fields use the generic parameter syntax for host values.
	value := param.value
	if bytes.IndexByte(value, ':') >= 0 && value[0] != '"' && value[0] != '[' {
		return errors.New("SIP field parameter IPv6 literal requires brackets")
	}
	return nil
}

func writeEntityList(w *sipURIWriter, kind messageHeaderKind, entries [][]byte) error {
	if err := validateEntityListCount(kind, len(entries)); err != nil {
		return err
	}
	for i, entry := range entries {
		if err := validateEntityListEntry(kind, entry, true); err != nil {
			return err
		}
		if i != 0 {
			w.put([]byte(", "))
		}
		w.put(entry)
	}
	return nil
}

func parseEntityRetryAfter(src []byte, dst *entityHeaderValue) error {
	dst.retrySeconds = 0
	dst.retryComment = nil
	clear(dst.parameters)
	dst.parameters = dst.parameters[:0]

	src = bytes.Trim(src, " \t")
	end := 0
	for end < len(src) && uriDigit(src[end]) {
		end++
	}
	delay, ok := parseURIUint(src[:end], math.MaxUint32)
	if !ok {
		return errors.New("invalid SIP Retry-After delay")
	}
	rest := bytes.TrimLeft(src[end:], " \t")
	var comment []byte
	if len(rest) > 0 && rest[0] == '(' {
		var err error
		comment, rest, err = parseEntityComment(rest)
		if err != nil {
			return err
		}
	}
	if err := parseRoutingParametersInto(rest, &dst.parameters); err != nil {
		clear(dst.parameters)
		dst.parameters = dst.parameters[:0]
		return err
	}
	for _, param := range dst.parameters {
		if err := validateEntityRetryParameter(param); err != nil {
			clear(dst.parameters)
			dst.parameters = dst.parameters[:0]
			return err
		}
	}
	dst.retrySeconds = uint32(delay)
	dst.retryComment = comment
	return nil
}

func validateEntityRetryParameter(param routingParameter) error {
	if text.CompareFold(param.name, []byte("duration")) == 0 {
		if _, ok := parseURIUint(param.value, math.MaxUint32); !param.hasValue || !ok {
			return errors.New("invalid SIP Retry-After duration")
		}
	}
	return validateEntityGenericParameter(param)
}

// parseEntityComment returns the original spelling inside the outermost
// parentheses. Iterate nested comments to keep stack use independent of depth.
func parseEntityComment(src []byte) (comment, rest []byte, err error) {
	depth := 1
	for i := 1; i < len(src); i++ {
		switch b := src[i]; {
		case b == '\\':
			if i+1 == len(src) || src[i+1] == '\r' || src[i+1] == '\n' || src[i+1] > 0x7f {
				return nil, nil, errors.New("invalid quoted pair in SIP Retry-After comment")
			}
			i++
		case b == '(':
			depth++
		case b == ')':
			depth--
			if depth == 0 {
				comment = src[1:i:i]
				if !utf8.Valid(comment) {
					return nil, nil, errors.New("invalid UTF-8 in SIP Retry-After comment")
				}
				return comment, src[i+1:], nil
			}
		case b < ' ' && b != '\t', b == 0x7f:
			return nil, nil, errors.New("invalid control character in SIP Retry-After comment")
		}
	}
	return nil, nil, errors.New("unclosed SIP Retry-After comment")
}

func writeEntityRetryAfter(w *sipURIWriter, value *entityHeaderValue) error {
	if err := validateRoutingParameters(value.parameters); err != nil {
		return err
	}
	var digits [10]byte
	w.put(strconv.AppendUint(digits[:0], uint64(value.retrySeconds), 10))
	if value.retryComment != nil {
		w.put([]byte(" ("))
		w.put(value.retryComment)
		w.put([]byte(")"))
	}
	for _, param := range value.parameters {
		putRoutingParameter(w, param)
	}
	return nil
}
