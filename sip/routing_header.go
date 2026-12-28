package sip

import (
	"bytes"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/sipforge/sipforge-go/internal/text"
)

const (
	HeaderFrom        HeaderType = HeaderType(messageHeaderFrom)        // From address.
	HeaderTo          HeaderType = HeaderType(messageHeaderTo)          // To address.
	HeaderContact     HeaderType = HeaderType(messageHeaderContact)     // Contact address or wildcard.
	HeaderRoute       HeaderType = HeaderType(messageHeaderRoute)       // Route address.
	HeaderRecordRoute HeaderType = HeaderType(messageHeaderRecordRoute) // Record-Route address.
	HeaderVia         HeaderType = HeaderType(messageHeaderVia)         // Via hop.
	HeaderCallID      HeaderType = HeaderType(messageHeaderCallID)      // Call-ID identifier.
	HeaderCSeq        HeaderType = HeaderType(messageHeaderCSeq)        // CSeq number and method.
)

type routingHeaderValue struct {
	address  *AddressHeader
	via      *ViaHeader
	sequence uint32
	method   Method
}

func (v *routingHeaderValue) clone(kind messageHeaderKind) *routingHeaderValue {
	if v == nil {
		return nil
	}
	switch kind {
	case messageHeaderVia:
		return &routingHeaderValue{via: v.via.clone()}
	case messageHeaderCSeq:
		return &routingHeaderValue{sequence: v.sequence, method: v.method.Clone()}
	default:
		return &routingHeaderValue{address: v.address.clone()}
	}
}

// routingParseStorage retains independently addressed typed slots between
// uses of parser scratch. Slot addresses do not move as rows are appended.
type headerParseStorage struct {
	rows   []*routingHeaderValue
	used   int
	entity entityParseStorage
}

func (s *headerParseStorage) reset() {
	s.discardFrom(0)
	s.entity.discardFrom(0)
}

func (s *headerParseStorage) discardFrom(start int) {
	if s == nil {
		return
	}
	for _, row := range s.rows[start:s.used] {
		if row.address != nil {
			row.address.reset()
		}
		if row.via != nil {
			row.via.reset()
		}
		row.sequence, row.method = 0, Method{}
	}
	s.used = start
}

func (s *headerParseStorage) next() *routingHeaderValue {
	if s == nil {
		return new(routingHeaderValue)
	}
	if s.used == len(s.rows) {
		s.rows = append(s.rows, new(routingHeaderValue))
	}
	row := s.rows[s.used]
	s.used++
	return row
}

func routingHeaderName(kind messageHeaderKind) string {
	switch kind {
	case messageHeaderFrom:
		return "From"
	case messageHeaderTo:
		return "To"
	case messageHeaderContact:
		return "Contact"
	case messageHeaderRoute:
		return "Route"
	case messageHeaderRecordRoute:
		return "Record-Route"
	case messageHeaderVia:
		return "Via"
	case messageHeaderCallID:
		return "Call-ID"
	case messageHeaderCSeq:
		return "CSeq"
	default:
		return ""
	}
}

func routingListHeader(kind messageHeaderKind) bool {
	switch kind {
	case messageHeaderContact, messageHeaderRoute, messageHeaderRecordRoute, messageHeaderVia:
		return true
	default:
		return false
	}
}

func appendParsedRoutingHeader(dst []messageHeader, raw messageHeader, storage *headerParseStorage) ([]messageHeader, error) {
	if routingHeaderName(raw.kind) == "" {
		return append(dst, raw), nil
	}
	start := len(dst)
	var used int
	if storage != nil {
		used = storage.used
	}
	rest := raw.value
	for {
		item, next, more := rest, []byte(nil), false
		if routingListHeader(raw.kind) {
			item, next, more = splitRoutingHeaderItem(rest)
		}
		row := raw
		row.value = slices.Clip(bytes.Trim(item, " \t"))
		if err := parseRoutingItem(&row, storage); err != nil {
			clear(dst[start:])
			storage.discardFrom(used)
			return dst[:start], err
		}
		if raw.kind == messageHeaderContact && row.routing.address.Wildcard() && (more || len(dst) != start) {
			clear(dst[start:])
			storage.discardFrom(used)
			return dst[:start], errors.New("SIP Contact wildcard must be solitary")
		}
		dst = append(dst, row)
		if !more {
			return dst, nil
		}
		rest = next
	}
}

func splitRoutingHeaderItem(src []byte) (item, rest []byte, more bool) {
	var quoted, bracketed bool
	for i := 0; i < len(src); i++ {
		ch := src[i]
		if quoted {
			switch ch {
			case '\\':
				i++
			case '"':
				quoted = false
			}
			continue
		}
		switch ch {
		case '"':
			quoted = !bracketed
		case '<':
			bracketed = true
		case '>':
			bracketed = false
		case ',':
			if !bracketed {
				return src[:i], src[i+1:], true
			}
		}
	}
	return src, nil, false
}

func parseRoutingItem(row *messageHeader, storage *headerParseStorage) error {
	if row.kind == messageHeaderCallID {
		return validateRoutingCallID(row.value)
	}
	parsed := storage.next()
	var err error
	switch row.kind {
	case messageHeaderFrom, messageHeaderTo, messageHeaderContact, messageHeaderRoute, messageHeaderRecordRoute:
		if parsed.address == nil {
			parsed.address = new(AddressHeader)
		}
		err = parseRoutingAddressInto(row.value, row.kind, parsed.address)
	case messageHeaderVia:
		if parsed.via == nil {
			parsed.via = new(ViaHeader)
		}
		err = parseRoutingViaInto(row.value, parsed.via)
	case messageHeaderCSeq:
		parsed.sequence, parsed.method, err = parseRoutingCSeq(row.value)
	default:
		return nil
	}
	if err != nil {
		return err
	}
	row.routing = parsed
	return nil
}

func validateRoutingCallID(src []byte) error {
	first, second, qualified := bytes.Cut(src, []byte("@"))
	if !validRoutingWord(first) || qualified && !validRoutingWord(second) {
		return errors.New("invalid SIP Call-ID")
	}
	return nil
}

func validRoutingWord(word []byte) bool {
	if len(word) == 0 {
		return false
	}
	const extra = "()<>:\\\"/[]?{}"
	for _, b := range word {
		if !messageTokenByte(b) && strings.IndexByte(extra, b) < 0 {
			return false
		}
	}
	return true
}

func parseRoutingCSeq(src []byte) (uint32, Method, error) {
	space := bytes.IndexAny(src, " \t")
	if space < 0 {
		return 0, Method{}, errors.New("SIP CSeq requires a number and method")
	}
	number, ok := parseURIUint(src[:space], math.MaxInt32)
	if !ok {
		return 0, Method{}, errors.New("SIP CSeq number out of range")
	}
	method, err := BorrowMethod(bytes.TrimLeft(src[space:], " \t"))
	if err != nil {
		return 0, Method{}, err
	}
	return uint32(number), method, nil
}

// Address returns the immutable typed address view for From, To, Contact,
// Route or Record-Route. It borrows the header's storage.
func (h Header) Address() (*AddressHeader, bool) {
	switch h.kind {
	case messageHeaderFrom, messageHeaderTo, messageHeaderContact, messageHeaderRoute, messageHeaderRecordRoute:
		if h.routing != nil {
			view := *h.routing.address
			return &view, true
		}
	}
	return nil, false
}

// Via returns the immutable typed hop view, borrowing header storage.
func (h Header) Via() (*ViaHeader, bool) {
	if h.kind != messageHeaderVia || h.routing == nil {
		return nil, false
	}
	view := *h.routing.via
	return &view, true
}

// CallID returns a read-only view of the typed Call-ID identifier.
func (h Header) CallID() ([]byte, bool) {
	if h.kind != messageHeaderCallID {
		return nil, false
	}
	return h.Value(), true
}

// CSeq returns the typed sequence number and borrowed method token.
func (h Header) CSeq() (uint32, Method, bool) {
	if h.kind != messageHeaderCSeq || h.routing == nil {
		return 0, Method{}, false
	}
	return h.routing.sequence, h.routing.method, true
}

// WriteToBuffer writes one SIP header without a terminating CRLF. A known
// routing field follows the typed grammar, including when constructed as a
// generic header. Use Message.WriteToBuffer to encode grouped values.
// Keep dst separate from any borrowed storage. Insufficient capacity returns
// zero and io.ErrShortBuffer. The destination can contain partial output on error.
func (h Header) WriteToBuffer(dst []byte) (int, error) {
	return h.WriteToBufferWithOptions(dst, HeaderWriteOptions{})
}

// WriteToBufferWithOptions writes a row using the selected typed name profile.
// The count, capacity and storage rules are those of WriteToBuffer.
func (h Header) WriteToBufferWithOptions(dst []byte, options HeaderWriteOptions) (int, error) {
	row := messageHeader(h)
	if row.kind == messageHeaderInvalid || !validMessageToken(row.name) ||
		!validHeaderFieldValue(classifyMessageHeader(row.name), row.value) {
		return 0, errors.New("invalid SIP header row")
	}
	if kind := genericTypedWireKind(row, true); primaryHeaderName(kind) != "" {
		if routingListHeader(kind) {
			if _, _, grouped := splitRoutingHeaderItem(row.value); grouped {
				return 0, errors.New("SIP header value contains more than one item")
			}
		}
		row.kind = kind
		row.value = bytes.Trim(row.value, " \t")
		if digestHeaderName(kind) != "" {
			if err := parseDigestHeader(&row); err != nil {
				return 0, err
			}
		} else if entityHeaderName(kind) != "" {
			if err := parseEntityHeader(&row, nil); err != nil {
				return 0, publicMessageCapacityError(err)
			}
		} else if err := parseRoutingItem(&row, nil); err != nil {
			return 0, err
		}
	}
	writer := sipURIWriter{remaining: dst}
	if err := writeHeaderRow(&writer, row, SIPURIProtocolRegistrationContact, &options); err != nil {
		return 0, err
	}
	if writer.short {
		return 0, io.ErrShortBuffer
	}
	return len(dst) - len(writer.remaining), nil
}

func genericTypedWireKind(row messageHeader, explicitProfile bool) messageHeaderKind {
	if row.kind == messageHeaderGeneric {
		kind := classifyMessageHeader(row.name)
		if !explicitProfile && (kind == messageHeaderContentLength || kind == messageHeaderContentType) {
			return messageHeaderInvalid
		}
		return kind
	}
	return messageHeaderInvalid
}

// prepareTypedWireRows validates constructed generic values of known fields
// without changing the types or spelling stored in Message.
func prepareTypedWireRows(rows []messageHeader, options *HeaderWriteOptions) ([]messageHeader, error) {
	var prepared []messageHeader
	for i, row := range rows {
		if row.routeHidden {
			if prepared == nil {
				prepared = make([]messageHeader, i, len(rows))
				copy(prepared, rows[:i])
			}
			var remaining bool
			row, remaining = omitFirstRouteValue(row)
			if !remaining {
				continue
			}
		}
		kind := genericTypedWireKind(row, options != nil)
		if primaryHeaderName(kind) == "" {
			if prepared != nil {
				prepared = append(prepared, row)
			}
			continue
		}
		if prepared == nil {
			prepared = make([]messageHeader, i, len(rows))
			copy(prepared, rows[:i])
		}
		row.kind = kind
		var err error
		prepared, err = appendParsedHeader(prepared, row, nil)
		if err != nil {
			return nil, err
		}
	}
	if prepared == nil {
		return rows, nil
	}
	return prepared, nil
}

func writeHeaderRow(w *sipURIWriter, row messageHeader, contactField SIPURIProtocolField, options *HeaderWriteOptions) error {
	name := row.name
	legacyEntity := options == nil && (row.kind == messageHeaderContentType || row.kind == messageHeaderContentLength)
	if !legacyEntity {
		if primary := headerProfileName(row.kind, options); primary != "" {
			name = []byte(primary)
		}
	}
	w.put(name)
	w.put([]byte(": "))
	switch row.kind {
	case messageHeaderFrom, messageHeaderTo:
		return row.routing.address.write(w, SIPURIWriteOptions{ProtocolField: SIPURIProtocolFromTo})
	case messageHeaderContact:
		return row.routing.address.write(w, SIPURIWriteOptions{ProtocolField: contactField})
	case messageHeaderRoute:
		return row.routing.address.write(w, SIPURIWriteOptions{ProtocolField: SIPURIProtocolRoute})
	case messageHeaderRecordRoute:
		return row.routing.address.write(w, SIPURIWriteOptions{ProtocolField: SIPURIProtocolRecordRoute})
	case messageHeaderVia:
		return row.routing.via.write(w)
	case messageHeaderCSeq:
		var digits [10]byte
		w.put(strconv.AppendUint(digits[:0], uint64(row.routing.sequence), 10))
		w.put([]byte(" "))
		w.put(row.routing.method.token)
	default:
		if !legacyEntity && entityHeaderName(row.kind) != "" {
			return writeEntityHeaderValue(w, row)
		}
		value := row.value
		switch classifyMessageHeader(row.name) {
		case messageHeaderContentType, messageHeaderContentLength:
			value = bytes.TrimRight(value, " \t")
		}
		w.put(value)
	}
	return nil
}

func messageContactField(start *messageStartLine, rows []messageHeader) SIPURIProtocolField {
	if start.status >= 300 && start.status < 400 {
		return SIPURIProtocolRedirectionContact
	}
	if start.method != nil {
		if bytes.Equal(start.method, []byte("REGISTER")) {
			return SIPURIProtocolRegistrationContact
		}
	} else {
		for _, row := range rows {
			if row.kind == messageHeaderCSeq && row.routing != nil && row.routing.method.Kind() == MethodRegister {
				return SIPURIProtocolRegistrationContact
			}
		}
	}
	return SIPURIProtocolDialogContact
}

type routingWireRows struct {
	singletons uint32
	contact    bool
	wildcard   bool
}

func (s *routingWireRows) assess(row messageHeader) error {
	switch row.kind {
	case messageHeaderFrom, messageHeaderTo, messageHeaderCallID, messageHeaderCSeq,
		messageHeaderMaxForwards, messageHeaderExpires, messageHeaderMinExpires, messageHeaderRetryAfter,
		messageHeaderEvent, messageHeaderSubscriptionState:
		mask := uint32(1) << (row.kind - messageHeaderFrom)
		if s.singletons&mask != 0 {
			return errors.New("repeated SIP singleton header")
		}
		s.singletons |= mask
	case messageHeaderContact:
		wildcard := row.routing.address.Wildcard()
		if s.wildcard || s.contact && wildcard {
			return errors.New("SIP Contact wildcard must be solitary")
		}
		s.contact, s.wildcard = true, wildcard
	}
	return nil
}

func emitRoutingURI(w *sipURIWriter, target *uriValue, options SIPURIWriteOptions) error {
	if !target.isBare() {
		return errors.New("missing or invalid SIP routing URI")
	}
	switch {
	case target.sip != nil:
		u := (*sipURI)(target.sip)
		field := uriProtocolField(options.ProtocolField - SIPURIProtocolRequest)
		mask, err := u.validatedProtocolRenderMask(field)
		if err != nil {
			return err
		}
		*w = u.emitURIFields(*w, mask)
	case target.telephone != nil:
		u := target.telephone
		if err := u.validateTelephoneProtocol(); err != nil {
			return err
		}
		parameters := u.parameters
		if !w.countOnly && len(parameters) > 1 {
			parameters = slices.Clone(parameters)
			sortTelephoneParameters(parameters)
		}
		*w = u.emitTelephoneFields(*w, parameters)
	case target.opaque != nil:
		if !validAbsoluteOpaqueContent(target.opaque.content) {
			return errors.New("invalid absolute SIP routing URI")
		}
		w.put(target.opaque.scheme)
		w.put([]byte(":"))
		w.put(target.opaque.content)
	}
	return nil
}

func (h messageHeader) matchesPrimaryName(name []byte) bool {
	if primary := h.primaryName(); primary != "" {
		return text.CompareFold([]byte(primary), name) == 0
	}
	return text.CompareFold(h.name, name) == 0
}
