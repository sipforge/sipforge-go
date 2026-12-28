package sip

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/url"
	"slices"
	"strings"

	"github.com/sipforge/sipforge-go/internal/text"
)

const (
	maxMultipartParts           = 128
	maxMultipartPartHeaderBytes = 64 << 10
	maxMultipartDepth           = 32
)

// Multipart is one counted MIME entity. Received containers are read-only and
// borrow their raw storage. Do not copy a Multipart by value. For constructed
// values, finish editing the container and its parts before reading, cloning
// or writing them concurrently.
type Multipart struct {
	media    messageMediaType
	boundary []byte
	raw      []byte
	parts    []*MultipartPart
}

// MultipartPart is one immediate MIME part. Received parts borrow their input
// and are read-only. Constructed parts can be attached to one container.
// Do not copy a MultipartPart by value. Call Clone for an independent part.
type MultipartPart struct {
	owner          *Multipart
	headers        []Header
	body           *Body
	detachedDigest bool
}

// ParseMultipart reads one complete MIME entity from src and copies the
// supplied media description. The returned entity borrows the counted src.
// Keep src stable while using the result or any view of it.
func ParseMultipart(src []byte, media MediaType) (*Multipart, error) {
	return parseMultipartValue(src, copyMediaDescription(media))
}

// NewMultipart constructs an empty multipart entity. The zero media type
// selects multipart/mixed. An empty boundary generates a value independently
// of any boundary in media.
func NewMultipart(media MediaType, boundary []byte) (*Multipart, error) {
	if len(media.Type) == 0 && len(media.Subtype) == 0 && len(media.Parameters) == 0 {
		media = MediaType{Type: []byte("multipart"), Subtype: []byte("mixed")}
	}
	if text.CompareFold(media.Type, []byte("multipart")) != 0 {
		return nil, errors.New("SIP multipart body requires a multipart media type")
	}
	if len(boundary) == 0 {
		boundary = []byte(multipart.NewWriter(io.Discard).Boundary())
	}
	if !validMultipartBoundary(boundary) {
		return nil, errors.New("invalid MIME multipart boundary")
	}
	params := make([]MediaParameter, 0, len(media.Parameters)+1)
	for _, param := range media.Parameters {
		if text.CompareFold(param.Name, []byte("boundary")) != 0 {
			params = append(params, param)
		}
	}
	media.Parameters = append(params, MediaParameter{Name: []byte("boundary"), Value: boundary})
	owned := copyMediaDescription(media)
	if err := validateMultipartWireMedia(owned); err != nil {
		return nil, err
	}
	return &Multipart{media: owned, boundary: owned.parameters[len(params)].value}, nil
}

func multipartBoundary(media messageMediaType) ([]byte, error) {
	if text.CompareFold(media.major, []byte("multipart")) != 0 || !validMultipartMediaToken(media.subtype) {
		return nil, errors.New("invalid MIME multipart media type")
	}
	var boundary []byte
	for _, param := range media.parameters {
		if text.CompareFold(param.name, []byte("boundary")) != 0 {
			continue
		}
		if boundary != nil || !validMultipartBoundary(param.value) {
			return nil, errors.New("invalid or repeated MIME multipart boundary")
		}
		boundary = param.value
	}
	if boundary == nil {
		return nil, errors.New("missing MIME multipart boundary")
	}
	return slices.Clip(boundary), nil
}

func validMultipartBoundary(boundary []byte) bool {
	if len(boundary) == 0 || len(boundary) > 70 || boundary[len(boundary)-1] == ' ' {
		return false
	}
	const punctuation = " '()+_,-./:=?"
	for _, b := range boundary {
		if !uriAlphanum(b) && strings.IndexByte(punctuation, b) < 0 {
			return false
		}
	}
	return true
}

// Boundary returns a read-only view of the selected boundary.
func (m *Multipart) Boundary() []byte {
	if m == nil {
		return nil
	}
	return slices.Clip(m.boundary)
}

// Raw returns the original received bytes as a read-only view. A constructed
// multipart has no received bytes.
func (m *Multipart) Raw() []byte {
	if m == nil {
		return nil
	}
	return slices.Clip(m.raw)
}

// MediaType returns an independently owned media description.
func (m *Multipart) MediaType() MediaType {
	if m == nil {
		return MediaType{}
	}
	return snapshotMessageMedia(m.media)
}

// Body returns an attachment for this multipart. Keep an attached constructed
// multipart and its parts stable during body operations.
func (m *Multipart) Body() *Body {
	if m == nil {
		return nil
	}
	return &Body{
		value:    messageBody{media: m.media, content: m.raw, multipart: m},
		borrowed: m.raw != nil,
	}
}

// PartCount returns the number of immediate parts.
func (m *Multipart) PartCount() int {
	if m == nil {
		return 0
	}
	return len(m.parts)
}

// PartAt returns the immediate part at a zero-based index or nil.
func (m *Multipart) PartAt(index int) *MultipartPart {
	if index < 0 || index >= m.PartCount() {
		return nil
	}
	return m.parts[index]
}

// AppendPart attaches a distinct prepared part to a constructed multipart.
// An attached part can be copied with Clone for reuse in another container.
func (m *Multipart) AppendPart(part *MultipartPart) error {
	if m == nil || m.raw != nil || part == nil || part.owner != nil || part.body == nil {
		return errors.New("multipart append requires a constructed entity and an unattached prepared part")
	}
	if len(m.parts) == maxMultipartParts {
		return errors.New("too many MIME multipart parts")
	}
	if err := m.checkAttachment(part.body); err != nil {
		return err
	}
	part.owner = m
	m.parts = append(m.parts, part)
	return nil
}

func (m *Multipart) checkAttachment(body *Body) error {
	if m == nil || body == nil || text.CompareFold(body.value.media.major, []byte("multipart")) != 0 {
		return nil
	}
	boundary, err := multipartBoundary(body.value.media)
	if err != nil {
		return err
	}
	if bytes.HasPrefix(boundary, m.boundary) {
		return errors.New("nested MIME boundary starts with its enclosing boundary")
	}
	if child := body.value.multipart; child != nil {
		return checkMultipartGraph(child, m, 1, make(map[*Multipart]int))
	}
	return nil
}

func checkMultipartGraph(child, parent *Multipart, depth int, visited map[*Multipart]int) error {
	if child == nil {
		return nil
	}
	if child == parent || depth >= maxMultipartDepth {
		return errors.New("cyclic or excessively nested MIME multipart attachment")
	}
	// A deeper visit gives the shared subtree a smaller remaining budget.
	if previous := visited[child]; previous >= depth {
		return nil
	}
	visited[child] = depth
	for _, part := range child.parts {
		if part == nil || part.body == nil {
			return errors.New("MIME multipart contains an unprepared part")
		}
		if err := checkMultipartGraph(part.body.value.multipart, parent, depth+1, visited); err != nil {
			return err
		}
	}
	return nil
}

// Clone detaches the container, media and parts from their source. A received
// clone retains its counted raw bytes and remains read-only. To edit an
// individual received part, call Clone on the value returned by PartAt.
func (m *Multipart) Clone() (*Multipart, error) { return m.cloneAtDepth(0, nil) }

type multipartCloneKey struct {
	entity *Multipart
	depth  int
}

type multipartCloneMemo map[multipartCloneKey]*Multipart

func (m *Multipart) cloneAtDepth(depth int, memo multipartCloneMemo) (*Multipart, error) {
	if m == nil {
		return nil, nil
	}
	if depth >= maxMultipartDepth {
		return nil, errors.New("MIME multipart nesting exceeds the limit")
	}
	key := multipartCloneKey{entity: m, depth: depth}
	if previous := memo[key]; previous != nil {
		return previous, nil
	}
	if memo == nil {
		memo = make(multipartCloneMemo)
	}
	media := m.media.clone()
	if m.raw != nil {
		cloned, err := parseMultipartValue(bytes.Clone(m.raw), media)
		if err != nil {
			return nil, err
		}
		memo[key] = cloned
		return cloned, nil
	}
	cloned := &Multipart{media: media, boundary: cloneURIBytes(m.boundary), parts: make([]*MultipartPart, 0, len(m.parts))}
	for _, part := range m.parts {
		copy, err := part.cloneAtDepth(depth+1, memo)
		if err != nil {
			return nil, err
		}
		copy.owner = cloned
		cloned.parts = append(cloned.parts, copy)
	}
	memo[key] = cloned
	return cloned, nil
}

// FindPartByMediaType finds the first matching immediate part after after.
// Use nil to start at the beginning. Only type and subtype are compared.
func (m *Multipart) FindPartByMediaType(media MediaType, after *MultipartPart) *MultipartPart {
	return m.findPart(after, func(part *MultipartPart) bool {
		actual := part.effectiveMedia()
		return text.CompareFold(actual.major, media.Type) == 0 &&
			text.CompareFold(actual.subtype, media.Subtype) == 0
	})
}

// FindPartByHeader finds the first immediate part after after with a matching
// field name under ASCII folding and a byte-for-byte value match.
func (m *Multipart) FindPartByHeader(name, value []byte, after *MultipartPart) *MultipartPart {
	return m.findPart(after, func(part *MultipartPart) bool {
		for _, header := range part.headers {
			if text.CompareFold(header.name, name) == 0 && bytes.Equal(header.value, value) {
				return true
			}
		}
		return false
	})
}

// FindPartByHeaderValue finds a part by a header's name and value.
func (m *Multipart) FindPartByHeaderValue(header Header, after *MultipartPart) *MultipartPart {
	return m.FindPartByHeader(header.WireName(), header.Value(), after)
}

// FindPartByContentID accepts a bare or bracketed identifier or a lowercase
// cid URL with optional brackets. URL escaped bytes are decoded once.
func (m *Multipart) FindPartByContentID(value []byte, after *MultipartPart) *MultipartPart {
	value = trimMultipartCIDBrackets(value)
	if address, isURL := bytes.CutPrefix(value, []byte("cid:")); isURL {
		return m.findPartByCIDURL(address, after)
	}
	return m.findPartByCIDValue(value, after)
}

// FindPartByCID finds a part referenced by an opaque CID URI.
func (m *Multipart) FindPartByCID(uri *URI, after *MultipartPart) *MultipartPart {
	if uri == nil || !strings.EqualFold(uri.Scheme(), "cid") {
		return nil
	}
	content, ok := uri.OpaqueContent()
	if !ok {
		return nil
	}
	return m.findPartByCIDURL(content, after)
}

func (m *Multipart) findPartByCIDURL(value []byte, after *MultipartPart) *MultipartPart {
	id, err := url.PathUnescape(string(value))
	if err != nil {
		return nil
	}
	return m.findPartByCIDValue([]byte(id), after)
}

func (m *Multipart) findPartByCIDValue(value []byte, after *MultipartPart) *MultipartPart {
	if len(value) == 0 {
		return nil
	}
	return m.findPart(after, func(part *MultipartPart) bool {
		for _, field := range part.headers {
			if text.CompareFold(field.name, []byte("Content-ID")) == 0 &&
				bytes.Equal(trimMultipartCIDBrackets(field.value), value) {
				return true
			}
		}
		return false
	})
}

func trimMultipartCIDBrackets(value []byte) []byte {
	value = bytes.Trim(value, " \t")
	if len(value) >= 2 && value[0] == '<' && value[len(value)-1] == '>' {
		return value[1 : len(value)-1]
	}
	return value
}

func (m *Multipart) findPart(after *MultipartPart, match func(*MultipartPart) bool) *MultipartPart {
	if m == nil {
		return nil
	}
	start := 0
	if after != nil {
		index := slices.Index(m.parts, after)
		if index < 0 {
			return nil
		}
		start = index + 1
	}
	for _, part := range m.parts[start:] {
		if match(part) {
			return part
		}
	}
	return nil
}
