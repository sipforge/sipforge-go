package sip

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/internal/framing"
	"github.com/sipforge/sipforge-go/internal/text"
)

type messageHeaderKind uint8

const (
	messageHeaderInvalid messageHeaderKind = iota
	messageHeaderGeneric
	messageHeaderContentType
	messageHeaderContentLength
	messageHeaderFrom
	messageHeaderTo
	messageHeaderContact
	messageHeaderRoute
	messageHeaderRecordRoute
	messageHeaderVia
	messageHeaderCallID
	messageHeaderCSeq
	messageHeaderAccept
	messageHeaderAllow
	messageHeaderRequire
	messageHeaderSupported
	messageHeaderUnsupported
	messageHeaderMaxForwards
	messageHeaderExpires
	messageHeaderMinExpires
	messageHeaderRetryAfter
	messageHeaderWWWAuthenticate
	messageHeaderProxyAuthenticate
	messageHeaderAuthorization
	messageHeaderProxyAuthorization
	messageHeaderEvent
	messageHeaderSubscriptionState
	messageHeaderAllowEvents
	messageHeaderKindCount
)

type messageHeader struct {
	name, value    []byte
	registeredName string
	kind           messageHeaderKind
	routeHidden    bool
	routing        *routingHeaderValue
	number         uint64
	entity         *entityHeaderValue
	digest         *DigestField
	bearer         *BearerField
}

func (h messageHeader) primaryName() string {
	if h.registeredName != "" {
		return h.registeredName
	}
	return primaryHeaderName(h.kind)
}

func classifyMessageHeader(name []byte) messageHeaderKind {
	switch {
	case text.CompareFold(name, []byte("Content-Type")) == 0, text.CompareFold(name, []byte("c")) == 0:
		return messageHeaderContentType
	case isContentLengthName(name):
		return messageHeaderContentLength
	case text.CompareFold(name, []byte("From")) == 0, text.CompareFold(name, []byte("f")) == 0:
		return messageHeaderFrom
	case text.CompareFold(name, []byte("To")) == 0, text.CompareFold(name, []byte("t")) == 0:
		return messageHeaderTo
	case text.CompareFold(name, []byte("Contact")) == 0, text.CompareFold(name, []byte("m")) == 0:
		return messageHeaderContact
	case text.CompareFold(name, []byte("Route")) == 0:
		return messageHeaderRoute
	case text.CompareFold(name, []byte("Record-Route")) == 0:
		return messageHeaderRecordRoute
	case text.CompareFold(name, []byte("Via")) == 0, text.CompareFold(name, []byte("v")) == 0:
		return messageHeaderVia
	case text.CompareFold(name, []byte("Call-ID")) == 0, text.CompareFold(name, []byte("i")) == 0:
		return messageHeaderCallID
	case text.CompareFold(name, []byte("CSeq")) == 0:
		return messageHeaderCSeq
	case text.CompareFold(name, []byte("Accept")) == 0:
		return messageHeaderAccept
	case text.CompareFold(name, []byte("Allow")) == 0:
		return messageHeaderAllow
	case text.CompareFold(name, []byte("Require")) == 0:
		return messageHeaderRequire
	case text.CompareFold(name, []byte("Supported")) == 0, text.CompareFold(name, []byte("k")) == 0:
		return messageHeaderSupported
	case text.CompareFold(name, []byte("Unsupported")) == 0:
		return messageHeaderUnsupported
	case text.CompareFold(name, []byte("Max-Forwards")) == 0:
		return messageHeaderMaxForwards
	case text.CompareFold(name, []byte("Expires")) == 0:
		return messageHeaderExpires
	case text.CompareFold(name, []byte("Min-Expires")) == 0:
		return messageHeaderMinExpires
	case text.CompareFold(name, []byte("Retry-After")) == 0:
		return messageHeaderRetryAfter
	case text.CompareFold(name, []byte("WWW-Authenticate")) == 0:
		return messageHeaderWWWAuthenticate
	case text.CompareFold(name, []byte("Proxy-Authenticate")) == 0:
		return messageHeaderProxyAuthenticate
	case text.CompareFold(name, []byte("Authorization")) == 0:
		return messageHeaderAuthorization
	case text.CompareFold(name, []byte("Proxy-Authorization")) == 0:
		return messageHeaderProxyAuthorization
	case text.CompareFold(name, []byte("Event")) == 0, text.CompareFold(name, []byte("o")) == 0:
		return messageHeaderEvent
	case text.CompareFold(name, []byte("Subscription-State")) == 0:
		return messageHeaderSubscriptionState
	case text.CompareFold(name, []byte("Allow-Events")) == 0, text.CompareFold(name, []byte("u")) == 0:
		return messageHeaderAllowEvents
	default:
		return messageHeaderGeneric
	}
}

func isContentLengthName(name []byte) bool {
	return framing.IsContentLengthName(name)
}

func borrowMessageHeader(name, value []byte) (messageHeader, error) {
	if !validMessageToken(name) {
		return messageHeader{}, errors.New("invalid SIP header name")
	}
	return borrowMessageHeaderValue(name, value)
}

func borrowMessageHeaderValue(name, value []byte) (messageHeader, error) {
	header := messageHeader{name: slices.Clip(name), kind: classifyMessageHeader(name)}
	if !validHeaderFieldValue(header.kind, value) {
		return header, errors.New("invalid SIP header value")
	}
	header.value = slices.Clip(value)
	return header, nil
}

func (h messageHeader) clone() messageHeader {
	if len(h.name) != 0 && len(h.value) != 0 && len(h.name) <= math.MaxInt-len(h.value) {
		// Keep the two spans disjoint with no capacity into the adjacent field.
		nameSize := len(h.name)
		owned := make([]byte, nameSize+len(h.value))
		copy(owned, h.name)
		copy(owned[nameSize:], h.value)
		h.name = owned[:nameSize:nameSize]
		h.value = owned[nameSize:]
	} else {
		// Preserve nil and empty slices and avoid combined-length overflow.
		h.name = slices.Clip(bytes.Clone(h.name))
		h.value = slices.Clip(bytes.Clone(h.value))
	}
	h.routing = h.routing.clone(h.kind)
	h.entity = h.entity.clone()
	if h.digest != nil {
		h.digest = &DigestField{params: h.digest.Parameters()}
	}
	if h.bearer != nil {
		field := *h.bearer
		h.bearer = &field
	}
	return h
}

// scanMessageHeader consumes a complete logical row including its terminating
// CRLF. The caller handles the empty line separating the header and body.
// A malformed complete row still reports its extent so the caller can continue.
func scanMessageHeader(src []byte, scratch *[]byte) (header messageHeader, consumed, lines int, err error) {
	return scanMessageHeaderWithRegistry(src, scratch, nil)
}

func scanMessageHeaderWithRegistry(src []byte, scratch *[]byte, registry *HeaderRegistry) (header messageHeader, consumed, lines int, err error) {
	end, consumed, lines := messageHeaderExtent(src, false)
	if consumed == 0 {
		return messageHeader{}, 0, 0, errors.New("missing SIP header CRLF")
	}

	header, err = parseCountedHeaderRow(src[:end:end], scratch, registry)
	return header, consumed, lines, err
}

func parseCountedHeaderRow(row []byte, scratch *[]byte, registry *HeaderRegistry) (messageHeader, error) {
	name, value, found := bytes.Cut(row, []byte(":"))
	name = bytes.TrimRight(name, " \t")
	if !found {
		candidate, rest := takeMessageMediaToken(name)
		if len(rest) == 0 || rest[0] == ' ' || rest[0] == '\t' {
			return messageHeader{name: candidate}, errors.New("missing SIP header separator")
		}
		return messageHeader{}, errors.New("missing SIP header separator")
	}
	if !validMessageToken(name) {
		return messageHeader{}, errors.New("invalid SIP header name")
	}
	return parseConfiguredHeaderField(name, value, scratch, registry)
}

func parseMessageHeaderValue(name, src []byte) (messageHeader, int, error) {
	return parseMessageHeaderValueWithRegistry(name, src, nil)
}

func parseMessageHeaderValueWithRegistry(name, src []byte, registry *HeaderRegistry) (messageHeader, int, error) {
	if !validMessageToken(name) {
		return messageHeader{}, 0, errors.New("invalid SIP header name")
	}
	end, consumed, _ := messageHeaderExtent(src, true)
	header, err := parseConfiguredHeaderField(name, src[:end:end], nil, registry)
	if err != nil {
		return header, 0, err
	}
	return header, consumed, nil
}

func parseConfiguredHeaderField(name, value []byte, scratch *[]byte, registry *HeaderRegistry) (messageHeader, error) {
	custom := registry.lookup(name)
	if custom == nil {
		return parseMessageHeaderField(name, value, scratch)
	}
	var foldedStart int
	if scratch != nil {
		foldedStart = len(*scratch)
	}
	row, err := parseMessageHeaderField(name, value, scratch)
	if err != nil {
		return row, err
	}
	if err := custom.parseValue(&row); err != nil {
		if scratch != nil {
			*scratch = (*scratch)[:foldedStart]
		}
		return row, err
	}
	return row, nil
}

// messageHeaderExtent reports the end of the field text, the consumed byte
// count and the number of CRLF pairs in the first logical row.
func messageHeaderExtent(src []byte, allowCountedEnd bool) (end, consumed, lines int) {
	return framing.HeaderExtent(src, allowCountedEnd)
}

func parseMessageHeaderField(name, value []byte, scratch *[]byte) (messageHeader, error) {
	if isContentLengthName(name) {
		digits := framing.ContentLengthValue(value)
		if len(digits) == 0 {
			return messageHeader{name: slices.Clip(name), kind: messageHeaderContentLength}, errors.New("invalid SIP Content-Length whitespace")
		}
		return borrowMessageHeaderValue(name, digits)
	}
	value = bytes.TrimLeft(value, " \t")
	before, after, folded := bytes.Cut(value, []byte("\r\n"))
	if !folded {
		return borrowMessageHeaderValue(name, value)
	}

	var normalized []byte
	if scratch != nil {
		normalized = *scratch
	}
	start := len(normalized)
	kind := classifyMessageHeader(name)
	quoteAware := hasHeaderQuotedPairs(kind)
	state := headerQuoteState{allowComment: kind == messageHeaderRetryAfter}
	for folded {
		var part []byte
		if quoteAware {
			end := 0
			for i, b := range before {
				if state.consume(b) || b != ' ' && b != '\t' {
					end = i + 1
				}
			}
			if state.escaped {
				if scratch != nil {
					*scratch = normalized[:start]
				}
				return messageHeader{name: slices.Clip(name), kind: kind}, errors.New("SIP quoted pair cannot cross a physical line")
			}
			part = before[:end]
		} else {
			part = bytes.TrimRight(before, " \t")
		}
		normalized = append(normalized, part...)
		normalized = append(normalized, ' ')
		before, after, folded = bytes.Cut(bytes.TrimLeft(after, " \t"), []byte("\r\n"))
	}
	normalized = append(normalized, before...)
	value = bytes.TrimLeft(normalized[start:], " \t")
	header, err := borrowMessageHeaderValue(name, value)
	if scratch != nil {
		if err != nil {
			// Keep any grown capacity so a later folded row can reuse it.
			normalized = normalized[:start]
		}
		*scratch = normalized
	}
	return header, err
}

func validMessageHeaderValue(value []byte) bool {
	for _, b := range value {
		if (b < ' ' && b != '\t') || b == 0x7f {
			return false
		}
	}
	return utf8.Valid(value)
}

func validHeaderFieldValue(kind messageHeaderKind, value []byte) bool {
	if validMessageHeaderValue(value) {
		return true
	}
	if !hasHeaderQuotedPairs(kind) || !utf8.Valid(value) {
		return false
	}
	state := headerQuoteState{allowComment: kind == messageHeaderRetryAfter}
	for _, b := range value {
		if state.consume(b) {
			if b > 0x7f || b == '\r' || b == '\n' {
				return false
			}
			continue
		}
		if (b < ' ' && b != '\t') || b == 0x7f {
			return false
		}
	}
	return !state.escaped
}

func hasHeaderQuotedPairs(kind messageHeaderKind) bool {
	switch kind {
	case messageHeaderContentType, messageHeaderAccept, messageHeaderFrom, messageHeaderTo,
		messageHeaderContact, messageHeaderRoute, messageHeaderRecordRoute, messageHeaderVia, messageHeaderRetryAfter,
		messageHeaderWWWAuthenticate, messageHeaderProxyAuthenticate, messageHeaderAuthorization, messageHeaderProxyAuthorization,
		messageHeaderEvent, messageHeaderSubscriptionState:
		return true
	default:
		return false
	}
}

type headerQuoteState struct {
	depth                int
	allowComment, quoted bool
	escaped              bool
}

// consume reports whether b is the escaped octet of a quoted pair.
func (s *headerQuoteState) consume(b byte) bool {
	if s.escaped {
		s.escaped = false
		return true
	}
	switch {
	case b == '\\' && (s.quoted || s.depth > 0):
		s.escaped = true
	case b == '"' && s.depth == 0:
		s.quoted = !s.quoted
	case s.allowComment && b == '(' && !s.quoted:
		s.depth++
	case b == ')' && s.depth > 0:
		s.depth--
	}
	return false
}
