package sip

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"strconv"
)

// Header is one SIP header row. The zero value describes no row. Name and
// Value return read-only views. Copying a Header by value keeps those views
// shared. Use Clone for independent storage.
type Header messageHeader

// HeaderType identifies a header row's representation.
type HeaderType uint8

const (
	// HeaderInvalid describes a missing row.
	HeaderInvalid HeaderType = HeaderType(messageHeaderInvalid)
	// HeaderGeneric describes a row with an ordinary unsplit text value.
	HeaderGeneric HeaderType = HeaderType(messageHeaderGeneric)
	// HeaderContentType identifies Content-Type metadata in a parsed envelope.
	HeaderContentType HeaderType = HeaderType(messageHeaderContentType)
	// HeaderContentLength identifies Content-Length metadata in a parsed envelope.
	HeaderContentLength HeaderType = HeaderType(messageHeaderContentLength)
)

// NewGenericHeader constructs a generic row with independent name and value
// bytes. The name must be a SIP token and the text value must fit in one row.
func NewGenericHeader(name, value []byte) (Header, error) {
	header, err := BorrowGenericHeader(name, value)
	if err != nil {
		return Header{}, err
	}
	return header.Clone(), nil
}

// BorrowGenericHeader constructs a generic row over the supplied name and
// value bytes. Keep both slices stable while the row or its views are in use.
// The name must be a SIP token and the text value must fit in one row.
func BorrowGenericHeader(name, value []byte) (Header, error) {
	row, err := borrowMessageHeader(name, value)
	if err != nil {
		return Header{}, err
	}
	row.kind = messageHeaderGeneric
	return Header(row), nil
}

// NewGenericUintHeader constructs an independent generic row whose value
// contains the decimal digits of value.
func NewGenericUintHeader(name []byte, value uint64) (Header, error) {
	return newGenericHeaderWithOwnedValue(name, strconv.AppendUint(nil, value, 10))
}

// NewGenericListHeader constructs an independent generic row by joining values
// in order with comma and space. An empty list produces an empty value.
func NewGenericListHeader(name []byte, values [][]byte) (Header, error) {
	const separator = ", "
	size := 0
	for i, value := range values {
		if i > 0 {
			if size > math.MaxInt-len(separator) {
				return Header{}, errors.New("SIP header list value is too large")
			}
			size += len(separator)
		}
		if size > math.MaxInt-len(value) {
			return Header{}, errors.New("SIP header list value is too large")
		}
		size += len(value)
	}
	joined := make([]byte, 0, size)
	for i, value := range values {
		if i > 0 {
			joined = append(joined, separator...)
		}
		joined = append(joined, value...)
	}
	return newGenericHeaderWithOwnedValue(name, joined)
}

func newGenericHeaderWithOwnedValue(name, value []byte) (Header, error) {
	header, err := BorrowGenericHeader(name, value)
	if err != nil {
		return Header{}, err
	}
	header.name = slices.Clip(bytes.Clone(header.name))
	return header, nil
}

// ParseHeaderValue parses one logical row value for name from src. For a typed
// routing field it accepts one item. Use Parse to expand grouped routing rows
// in an envelope. The count includes the terminating CRLF when present. The
// result can borrow name and src, which must stay stable while the row or its
// views are in use.
func ParseHeaderValue(name, src []byte) (header Header, consumed int, err error) {
	var parser Parser
	return parser.ParseHeaderValue(name, src)
}

// ParseHeaderValue parses one logical row using the configured registry. The
// count includes the terminating CRLF when present. Input and result storage
// follow the same borrowing rules as the package-level ParseHeaderValue.
func (p *Parser) ParseHeaderValue(name, src []byte) (header Header, consumed int, err error) {
	row, consumed, err := parseMessageHeaderValueWithRegistry(name, src, p.headerRegistry())
	if err != nil {
		return Header{}, 0, err
	}
	if digestHeaderName(row.kind) != "" {
		if err := parseDigestHeader(&row); err != nil {
			return Header{}, 0, err
		}
	} else if entityHeaderName(row.kind) != "" {
		if err := parseEntityHeader(&row, nil); err != nil {
			return Header{}, 0, err
		}
	} else if routingHeaderName(row.kind) != "" {
		if routingListHeader(row.kind) {
			if _, _, grouped := splitRoutingHeaderItem(row.value); grouped {
				return Header{}, 0, errors.New("SIP header value contains more than one item")
			}
		}
		row.value = slices.Clip(bytes.Trim(row.value, " \t"))
		if err := parseRoutingItem(&row, nil); err != nil {
			return Header{}, 0, err
		}
	}
	return Header(row), consumed, nil
}

// Name returns a read-only view of the primary field name.
func (h Header) Name() []byte {
	if primary := messageHeader(h).primaryName(); primary != "" {
		name := []byte(primary)
		return slices.Clip(name)
	}
	return slices.Clip(h.name)
}

// WireName returns a read-only view of the name as originally supplied.
func (h Header) WireName() []byte { return slices.Clip(h.name) }

// Value returns a read-only view of the logical field value.
func (h Header) Value() []byte {
	return slices.Clip(h.value)
}

// Type reports the row representation.
func (h Header) Type() HeaderType {
	return HeaderType(h.kind)
}

// Clone copies the row into independent storage.
func (h Header) Clone() Header {
	return Header(messageHeader(h).clone())
}

// HeaderCount returns the number of ordered rows.
func (m *Message) HeaderCount() int {
	if m == nil {
		return 0
	}
	return len(m.envelope.rows)
}

// HeaderAt returns the row at index. The index is zero-based. The row can
// borrow the message's input or scratch storage.
func (m *Message) HeaderAt(index int) (Header, bool) {
	if index < 0 || index >= m.HeaderCount() {
		return Header{}, false
	}
	row := m.envelope.rows[index]
	row.routeHidden = false
	return Header(row), true
}

// FindHeaderByType returns the first matching row at or after start. The
// index is zero-based, with -1 returned when no row matches.
func (m *Message) FindHeaderByType(kind HeaderType, start int) (int, Header, bool) {
	if m == nil {
		return -1, Header{}, false
	}
	index := m.envelope.findHeaderByType(messageHeaderKind(kind), start)
	header, ok := m.HeaderAt(index)
	return index, header, ok
}

// FindHeaderByName returns the first row at or after start whose primary name
// (as returned by Header.Name) matches name or alternate under ASCII case
// folding. Use nil to omit alternate. The index is zero-based, with -1
// returned when no row matches.
func (m *Message) FindHeaderByName(name, alternate []byte, start int) (int, Header, bool) {
	if m == nil {
		return -1, Header{}, false
	}
	index := m.envelope.findHeaderByName(name, alternate, start)
	header, ok := m.HeaderAt(index)
	return index, header, ok
}

// AppendHeader appends an independent copy of header to the ordered rows.
func (m *Message) AppendHeader(header Header) error {
	if err := m.checkEditable(); err != nil {
		return err
	}
	if header.kind == messageHeaderInvalid {
		return errors.New("cannot append an invalid SIP header")
	}
	if cap(m.envelope.rows) == 2 && len(m.envelope.rows) == 2 {
		// Common SIP messages need five to seven identity and routing rows.
		// Grow past four once the first two rows are full, keeping small
		// messages inexpensive.
		m.envelope.rows = slices.Grow(m.envelope.rows, 6)
	}
	m.envelope.rows = append(m.envelope.rows, messageHeader(header).clone())
	if m.routeRewrite != nil && isRequestRoute(messageHeader(header)) {
		m.routeRewrite = nil
	}
	m.refreshHeaderMedia(header.name)
	return nil
}

// ReplaceHeader replaces the row at the zero-based index with an independent
// copy of header.
func (m *Message) ReplaceHeader(index int, header Header) error {
	if err := m.checkEditable(); err != nil {
		return err
	}
	if index < 0 || index >= m.HeaderCount() {
		return errors.New("SIP header index is out of range")
	}
	if header.kind == messageHeaderInvalid {
		return errors.New("cannot replace a SIP header with an invalid row")
	}
	previous := m.envelope.rows[index]
	m.envelope.rows[index] = messageHeader(header).clone()
	if m.routeRewrite != nil && (isRequestRoute(previous) || isRequestRoute(messageHeader(header))) {
		m.routeRewrite = nil
	}
	if classifyMessageHeader(previous.name) == messageHeaderContentType {
		m.refreshHeaderMedia(previous.name)
	} else {
		m.refreshHeaderMedia(header.name)
	}
	return nil
}

// RemoveHeaderByType removes the first matching row at or after start. The
// returned row can borrow the message's input or scratch storage.
func (m *Message) RemoveHeaderByType(kind HeaderType, start int) (Header, bool, error) {
	if err := m.checkEditable(); err != nil {
		return Header{}, false, err
	}
	index := m.envelope.findHeaderByType(messageHeaderKind(kind), start)
	if index < 0 {
		return Header{}, false, nil
	}
	row, _ := m.envelope.removeHeaderByType(messageHeaderKind(kind), index)
	if state := m.routeRewrite; state != nil {
		if isRequestRoute(row) {
			m.routeRewrite = nil
		} else {
			if index < state.firstIndex {
				state.firstIndex--
			}
			if index < state.tailIndex {
				state.tailIndex--
			}
		}
	}
	m.refreshHeaderMedia(row.name)
	row.routeHidden = false
	return Header(row), true, nil
}

func (m *Message) refreshHeaderMedia(name []byte) {
	if m.body == nil && len(m.envelope.payload) != 0 && classifyMessageHeader(name) == messageHeaderContentType {
		m.envelope.media = m.envelope.bodyMedia()
	}
}
