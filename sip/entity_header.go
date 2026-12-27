package sip

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"strconv"
)

const (
	HeaderAccept      HeaderType = HeaderType(messageHeaderAccept)      // Accept media ranges.
	HeaderAllow       HeaderType = HeaderType(messageHeaderAllow)       // Allow methods.
	HeaderRequire     HeaderType = HeaderType(messageHeaderRequire)     // Require option tags.
	HeaderSupported   HeaderType = HeaderType(messageHeaderSupported)   // Supported option tags.
	HeaderUnsupported HeaderType = HeaderType(messageHeaderUnsupported) // Unsupported option tags.
	HeaderMaxForwards HeaderType = HeaderType(messageHeaderMaxForwards) // Max-Forwards hop count.
	HeaderExpires     HeaderType = HeaderType(messageHeaderExpires)     // Expires interval.
	HeaderMinExpires  HeaderType = HeaderType(messageHeaderMinExpires)  // Min-Expires interval.
	HeaderRetryAfter  HeaderType = HeaderType(messageHeaderRetryAfter)  // Retry-After interval and parameters.
)

// RetryAfterValue is an independently owned snapshot of a Retry-After field.
// A nil Comment means that no comment was present.
type RetryAfterValue struct {
	Delay      uint32
	Comment    []byte
	Parameters []HeaderParameter
}

// HeaderWriteOptions selects a local profile for header names.
// The zero value uses canonical names.
type HeaderWriteOptions struct {
	CompactNames bool
}

type entityHeaderValue struct {
	entries      [][]byte
	eventToken   []byte
	retrySeconds uint32
	retryComment []byte
	parameters   []routingParameter
	media        messageMediaType
	mediaParams  []routingParameter
}

func (e *entityHeaderValue) reset() {
	entries := e.entries
	if cap(entries) > entityListLimit {
		entries = nil
	} else {
		clear(entries)
	}
	media := e.media.parameters
	if cap(media) > retainedRoutingParameters {
		media = nil
	} else {
		clear(media)
	}
	*e = entityHeaderValue{
		entries: entries[:0], parameters: resetRoutingParameters(e.parameters),
		media: messageMediaType{parameters: media[:0]}, mediaParams: resetRoutingParameters(e.mediaParams),
	}
}

func (e *entityHeaderValue) clone() *entityHeaderValue {
	if e == nil {
		return nil
	}
	out := *e
	out.entries = slices.Clone(e.entries)
	for i := range out.entries {
		out.entries[i] = cloneURIBytes(out.entries[i])
	}
	out.retryComment = cloneURIBytes(e.retryComment)
	out.eventToken = cloneURIBytes(e.eventToken)
	out.parameters = cloneRoutingParameters(e.parameters)
	out.media = e.media.clone()
	out.mediaParams = cloneRoutingParameters(e.mediaParams)
	return &out
}

type entityParseStorage struct {
	rows []*entityHeaderValue
	used int
}

func (s *entityParseStorage) next() *entityHeaderValue {
	if s == nil {
		return new(entityHeaderValue)
	}
	if s.used == len(s.rows) {
		s.rows = append(s.rows, new(entityHeaderValue))
	}
	value := s.rows[s.used]
	s.used++
	return value
}

func (s *entityParseStorage) discardFrom(start int) {
	if s == nil {
		return
	}
	for _, row := range s.rows[start:s.used] {
		row.reset()
	}
	s.used = start
}

func entityHeaderName(kind messageHeaderKind) string {
	switch kind {
	case messageHeaderAccept:
		return "Accept"
	case messageHeaderAllow:
		return "Allow"
	case messageHeaderRequire:
		return "Require"
	case messageHeaderSupported:
		return "Supported"
	case messageHeaderUnsupported:
		return "Unsupported"
	case messageHeaderMaxForwards:
		return "Max-Forwards"
	case messageHeaderExpires:
		return "Expires"
	case messageHeaderMinExpires:
		return "Min-Expires"
	case messageHeaderRetryAfter:
		return "Retry-After"
	case messageHeaderEvent:
		return "Event"
	case messageHeaderSubscriptionState:
		return "Subscription-State"
	case messageHeaderAllowEvents:
		return "Allow-Events"
	case messageHeaderContentLength:
		return "Content-Length"
	case messageHeaderContentType:
		return "Content-Type"
	default:
		return ""
	}
}

func primaryHeaderName(kind messageHeaderKind) string {
	if name := routingHeaderName(kind); name != "" {
		return name
	}
	if name := digestHeaderName(kind); name != "" {
		return name
	}
	return entityHeaderName(kind)
}

func compactHeaderName(kind messageHeaderKind) string {
	switch kind {
	case messageHeaderVia:
		return "v"
	case messageHeaderFrom:
		return "f"
	case messageHeaderTo:
		return "t"
	case messageHeaderContact:
		return "m"
	case messageHeaderCallID:
		return "i"
	case messageHeaderSupported:
		return "k"
	case messageHeaderContentType:
		return "c"
	case messageHeaderContentLength:
		return "l"
	case messageHeaderEvent:
		return "o"
	case messageHeaderAllowEvents:
		return "u"
	default:
		return ""
	}
}

func headerProfileName(kind messageHeaderKind, options *HeaderWriteOptions) string {
	if options != nil && options.CompactNames {
		if compact := compactHeaderName(kind); compact != "" {
			return compact
		}
	}
	return primaryHeaderName(kind)
}

func isEntityList(kind messageHeaderKind) bool {
	return kind >= messageHeaderAccept && kind <= messageHeaderUnsupported || kind == messageHeaderAllowEvents
}

func isEntityNumber(kind messageHeaderKind) bool {
	switch kind {
	case messageHeaderContentLength, messageHeaderMaxForwards, messageHeaderExpires, messageHeaderMinExpires:
		return true
	default:
		return false
	}
}

func parseEntityHeader(row *messageHeader, storage *entityParseStorage) error {
	row.value = slices.Clip(bytes.Trim(row.value, " \t"))
	if isEntityNumber(row.kind) {
		value, err := parseEntityNumber(row.kind, row.value)
		if row.kind == messageHeaderContentLength && errors.Is(err, strconv.ErrRange) {
			return errMessageSizeOverflow
		}
		row.number = value
		return err
	}
	start := 0
	if storage != nil {
		start = storage.used
	}
	value := storage.next()
	var err error
	switch {
	case row.kind == messageHeaderContentType:
		err = parseEntityContentType(row.value, value)
	case row.kind == messageHeaderRetryAfter:
		err = parseEntityRetryAfter(row.value, value)
	case row.kind == messageHeaderEvent || row.kind == messageHeaderSubscriptionState:
		err = parseEventEntity(row.kind, row.value, value)
	case isEntityList(row.kind):
		err = parseEntityList(row.kind, row.value, &value.entries)
	}
	if err != nil {
		storage.discardFrom(start)
		return err
	}
	row.entity = value
	return nil
}

func appendParsedHeader(dst []messageHeader, row messageHeader, storage *headerParseStorage) ([]messageHeader, error) {
	if digestHeaderName(row.kind) != "" {
		if err := parseDigestHeader(&row); err != nil {
			return dst, err
		}
		return append(dst, row), nil
	}
	if entityHeaderName(row.kind) != "" {
		var entity *entityParseStorage
		if storage != nil {
			entity = &storage.entity
		}
		if err := parseEntityHeader(&row, entity); err != nil {
			return dst, err
		}
		return append(dst, row), nil
	}
	return appendParsedRoutingHeader(dst, row, storage)
}

// ListValues returns a new slice containing read-only views of list entries.
// The boolean distinguishes a typed empty list from another kind of header.
// The parser validates all entries and retains at most the first 32, which
// are also the entries used for typed serialization. Allow-Events retains
// all package names in the row.
func (h Header) ListValues() ([][]byte, bool) {
	if !isEntityList(h.kind) || h.entity == nil {
		return nil, false
	}
	return slices.Clone(h.entity.entries), true
}

// NumericValue returns the number of octets, hops or seconds represented by
// a typed Content-Length, Max-Forwards, Expires or Min-Expires field.
func (h Header) NumericValue() (uint64, bool) {
	return h.number, isEntityNumber(h.kind)
}

// RetryAfter returns an independent snapshot of a typed Retry-After field.
func (h Header) RetryAfter() (RetryAfterValue, bool) {
	if h.kind != messageHeaderRetryAfter || h.entity == nil {
		return RetryAfterValue{}, false
	}
	return RetryAfterValue{
		Delay: h.entity.retrySeconds, Comment: cloneURIBytes(h.entity.retryComment),
		Parameters: snapshotRoutingParameters(h.entity.parameters),
	}, true
}

// ContentType returns an independent snapshot of a typed Content-Type field.
func (h Header) ContentType() (MediaType, bool) {
	if h.kind != messageHeaderContentType || h.entity == nil {
		return MediaType{}, false
	}
	return snapshotMessageMedia(h.entity.media), true
}

func writeEntityHeaderValue(w *sipURIWriter, row messageHeader) error {
	switch {
	case isEntityNumber(row.kind):
		var digits [20]byte
		w.put(strconv.AppendUint(digits[:0], row.number, 10))
		return nil
	case row.kind == messageHeaderContentType && row.entity != nil:
		return writeEntityContentType(w, row.entity)
	case row.kind == messageHeaderRetryAfter && row.entity != nil:
		return writeEntityRetryAfter(w, row.entity)
	case (row.kind == messageHeaderEvent || row.kind == messageHeaderSubscriptionState) && row.entity != nil:
		w.put(row.entity.eventToken)
		for _, parameter := range row.entity.parameters {
			putRoutingParameter(w, parameter)
		}
		return nil
	case isEntityList(row.kind) && row.entity != nil:
		return writeEntityList(w, row.kind, row.entity.entries)
	default:
		return errors.New("invalid SIP typed entity field")
	}
}

func contentLengthSize(row messageHeader) (int, error) {
	n, err := parseEntityNumber(messageHeaderContentLength, bytes.Trim(row.value, " \t"))
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return 0, errMessageSizeOverflow
		}
		return 0, err
	}
	if n > math.MaxInt {
		return 0, errMessageSizeOverflow
	}
	return int(n), nil
}
