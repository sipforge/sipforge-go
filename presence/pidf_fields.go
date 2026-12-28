package presence

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/xmltree"
)

// Element exposes the tuple's lexical subtree.
func (t *PIDFTuple) Element() *xmltree.Element {
	if t == nil {
		return nil
	}
	return t.element
}

// ID borrows the lexical XML ID attribute.
func (t *PIDFTuple) ID() []byte {
	return pidfAttributeValue(t.Element(), "id")
}

// SetID replaces the tuple's ID with an owned, unique XML ID.
func (t *PIDFTuple) SetID(id string) error {
	if t.Element() == nil || !validPIDFId(id) || t.document.findTuple(id, t.element) != nil ||
		richIDInUse(t.document.root, pidfAncestorScope(t.document.root), id) {
		return fmt.Errorf("%w: invalid or duplicate tuple ID", ErrInvalidPIDF)
	}
	if attribute := findPIDFAttribute(t.element, "id"); attribute != nil {
		attribute.Value = []byte(id)
		return nil
	}
	return t.element.AppendAttribute(&xmltree.Attribute{Name: []byte("id"), Value: []byte(id)})
}

// Basic reports whether basic availability is open and whether it is present.
func (t *PIDFTuple) Basic() (open, present bool) {
	status := t.child(pidfStatus)
	if status == nil {
		return false, false
	}
	basic := findPIDFChild(status, pidfBasic, t.element, t.document.root)
	if basic == nil {
		return false, false
	}
	return pidfBasicValue(basic.Content)
}

// SetBasic updates basic availability, inserting it before extension values.
func (t *PIDFTuple) SetBasic(open bool) error {
	if t.Element() == nil {
		return ErrInvalidPIDF
	}
	status, err := t.ensureChild(pidfStatus, "status")
	if err != nil {
		return err
	}
	basic := findPIDFChild(status, pidfBasic, t.element, t.document.root)
	if basic == nil {
		basic, err = newPIDFChild(status, "basic")
		if err != nil {
			return err
		}
		if err := status.InsertChild(0, basic); err != nil {
			return err
		}
	}
	if open {
		basic.Content = []byte("open")
	} else {
		basic.Content = []byte("closed")
	}
	return nil
}

// Contact borrows the lexical contact URI, if present.
func (t *PIDFTuple) Contact() []byte {
	if node := t.child(pidfContact); node != nil {
		return node.Content
	}
	return nil
}

// SetContact copies a lexical XML contact URI into the tuple. Empty input
// removes the contact and its priority.
func (t *PIDFTuple) SetContact(value []byte) error {
	if t.Element() == nil {
		return ErrInvalidPIDF
	}
	if len(value) == 0 {
		t.element.RemoveChild(t.child(pidfContact))
		return nil
	}
	if !validPIDFLexicalURI(value) {
		return fmt.Errorf("%w: invalid contact URI", ErrInvalidPIDF)
	}
	node, err := t.ensureChild(pidfContact, "contact")
	if err != nil {
		return err
	}
	node.Content = bytes.Clone(value)
	return nil
}

// Priority borrows the lexical priority attribute, if present.
func (t *PIDFTuple) Priority() []byte {
	return pidfAttributeValue(t.child(pidfContact), "priority")
}

// SetPriority copies a lexical priority onto an existing contact. Empty
// input clears the optional attribute.
func (t *PIDFTuple) SetPriority(value []byte) error {
	if t.Element() == nil {
		return ErrInvalidPIDF
	}
	node := t.child(pidfContact)
	attribute := findPIDFAttribute(node, "priority")
	if len(value) == 0 {
		if attribute != nil {
			node.RemoveAttribute(attribute)
		}
		return nil
	}
	if node == nil || !validPIDFPriority(value) {
		return fmt.Errorf("%w: a contact and valid priority are required", ErrInvalidPIDF)
	}
	if attribute != nil {
		attribute.Value = bytes.Clone(value)
		return nil
	}
	return node.AppendAttribute(&xmltree.Attribute{Name: []byte("priority"), Value: bytes.Clone(value)})
}

// Timestamp borrows the lexical timestamp, if present.
func (t *PIDFTuple) Timestamp() []byte {
	if node := t.child(pidfTimestamp); node != nil {
		return node.Content
	}
	return nil
}

// SetTimestamp copies a lexical XML timestamp into the tuple. Empty input
// removes the timestamp.
func (t *PIDFTuple) SetTimestamp(value []byte) error {
	if t.Element() == nil {
		return ErrInvalidPIDF
	}
	if len(value) == 0 {
		t.element.RemoveChild(t.child(pidfTimestamp))
		return nil
	}
	if !validPIDFTimestamp(value) {
		return fmt.Errorf("%w: invalid timestamp", ErrInvalidPIDF)
	}
	node, err := t.ensureChild(pidfTimestamp, "timestamp")
	if err != nil {
		return err
	}
	node.Content = bytes.Clone(value)
	return nil
}

// SetBorrowedTimestamp sets the lexical text of an existing timestamp.
// The tuple borrows exactly value's length. Keep those bytes stable while
// reading or writing the document. Use SetTimestamp for independent storage.
func (t *PIDFTuple) SetBorrowedTimestamp(value []byte) error {
	node := t.child(pidfTimestamp)
	if node == nil || !validPIDFTimestamp(value) {
		return fmt.Errorf("%w: an existing timestamp and valid value are required", ErrInvalidPIDF)
	}
	node.Content = value[:len(value):len(value)]
	return nil
}

// Notes returns the tuple's direct PIDF notes.
func (t *PIDFTuple) Notes() []*xmltree.Element {
	if t.Element() == nil {
		return nil
	}
	return pidfNotes(t.element, t.document.root)
}

// AddNote adds a tuple note with optional XML language.
func (t *PIDFTuple) AddNote(text, lang string) (*xmltree.Element, error) {
	if t.Element() == nil {
		return nil, ErrInvalidPIDF
	}
	return addPIDFNote(t.element, pidfTuple, text, lang, t.document.root)
}

func (t *PIDFTuple) child(kind pidfKind) *xmltree.Element {
	if t.Element() == nil {
		return nil
	}
	return findPIDFChild(t.element, kind, t.document.root)
}

func (t *PIDFTuple) ensureChild(kind pidfKind, local string) (*xmltree.Element, error) {
	if existing := t.child(kind); existing != nil {
		return existing, nil
	}
	child, err := newPIDFChild(t.element, local)
	if err != nil {
		return nil, err
	}
	if err := insertPIDFChild(t.element, child, pidfTuple, kind, t.document.root); err != nil {
		return nil, err
	}
	return child, nil
}

func findPIDFChild(parent *xmltree.Element, kind pidfKind, outer ...*xmltree.Element) *xmltree.Element {
	scope := pidfAncestorScope(outer...).child(parent)
	for _, child := range parent.Children() {
		if scope.elementKind(child) == kind {
			return child
		}
	}
	return nil
}

func pidfNotes(parent *xmltree.Element, outer ...*xmltree.Element) []*xmltree.Element {
	var notes []*xmltree.Element
	scope := pidfAncestorScope(outer...).child(parent)
	for _, child := range parent.Children() {
		if scope.elementKind(child) == pidfNote {
			notes = append(notes, child)
		}
	}
	return notes
}

func addPIDFNote(parent *xmltree.Element, parentKind pidfKind, text, lang string, outer ...*xmltree.Element) (*xmltree.Element, error) {
	note, err := newPIDFChild(parent, "note")
	if err != nil {
		return nil, err
	}
	note.Content, err = escapePIDFNote(text)
	if err != nil {
		return nil, err
	}
	if lang != "" {
		value, err := escapePIDFText(lang)
		if err != nil {
			return nil, err
		}
		if err := note.AppendAttribute(&xmltree.Attribute{Name: []byte("xml:lang"), Value: value}); err != nil {
			return nil, err
		}
	}
	if err := insertPIDFChild(parent, note, parentKind, pidfNote, outer...); err != nil {
		return nil, err
	}
	return note, nil
}

func decodePIDFText(value []byte) (string, error) {
	if len(value) > xmltree.MaxInputBytes {
		return "", fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
	}
	if bytes.IndexByte(value, '<') >= 0 {
		return "", ErrInvalidPIDF
	}
	if !bytes.ContainsAny(value, "&\r") && !bytes.Contains(value, []byte("]]>")) {
		plain := string(value)
		if !validPIDFText(plain) {
			return "", ErrInvalidPIDF
		}
		return plain, nil
	}
	reader := strings.NewReader("<text>" + string(value) + "</text>")
	var plain string
	if err := xml.NewDecoder(reader).Decode(&plain); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidPIDF, err)
	}
	return plain, nil
}

func escapePIDFText(value string) ([]byte, error) {
	if len(value) > xmltree.MaxInputBytes {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
	}
	if !validPIDFText(value) {
		return nil, ErrInvalidPIDF
	}
	var encoded bytes.Buffer
	if err := xml.EscapeText(&encoded, []byte(value)); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, err)
	}
	return encoded.Bytes(), nil
}

func escapePIDFNote(value string) ([]byte, error) {
	escaped, err := escapePIDFText(value)
	if len(escaped) != 0 && escaped[0] == ' ' {
		// A leading reference keeps the note's whitespace through lexical parsing.
		escaped = append([]byte("&#32;"), escaped[1:]...)
	}
	return escaped, err
}

func validPIDFText(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r != '\t' && r != '\n' && r != '\r' && (r < 0x20 || r > 0xD7FF) &&
			(r < 0xE000 || r > 0xFFFD) && r < 0x10000 {
			return false
		}
	}
	return true
}

func pidfBasicValue(value []byte) (bool, bool) {
	text, err := decodePIDFText(value)
	if err != nil {
		return false, false
	}
	switch text {
	case "open":
		return true, true
	case "closed":
		return false, true
	default:
		return false, false
	}
}

func validPIDFLexicalURI(value []byte) bool {
	text, err := decodePIDFText(value)
	return err == nil && validPIDFURI(strings.Trim(text, " \t\r\n"))
}

func validPIDFURI(value string) bool {
	scheme := pidfAbsoluteURIScheme(value)
	if scheme == "" || len(value) <= len(scheme)+1 {
		return false
	}
	switch strings.ToLower(scheme) {
	case "sip", "sips", "tel":
		u, err := sip.ParseURI([]byte(value), sip.URIParseOptions{})
		return err == nil && u.Kind() != sip.URINameAddress
	default:
		return true
	}
}

func pidfAbsoluteURIScheme(value string) string {
	if len(value) > xmltree.MaxInputBytes {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" {
		return ""
	}
	for i := 0; i < len(value); i++ {
		b := value[i]
		switch {
		case b == '%':
			if i+2 >= len(value) || !pidfHex(value[i+1]) || !pidfHex(value[i+2]) {
				return ""
			}
			i += 2
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9',
			strings.IndexByte("-._~:/?#[]@!$&'()*+,;=", b) >= 0:
		default:
			return ""
		}
	}
	return parsed.Scheme
}

func pidfHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'F' || b >= 'a' && b <= 'f'
}

func validPIDFPriority(value []byte) bool {
	decoded, err := decodePIDFText(value)
	if err != nil {
		return false
	}
	whole, fraction, _ := strings.Cut(strings.Trim(decoded, " \t\r\n"), ".")
	if (whole != "0" && whole != "1") || len(fraction) > 3 {
		return false
	}
	for _, digit := range fraction {
		if digit < '0' || digit > '9' || whole == "1" && digit != '0' {
			return false
		}
	}
	return true
}

func validPIDFTimestamp(value []byte) bool {
	decoded, err := decodePIDFText(value)
	if err != nil {
		return false
	}
	stamp := strings.Trim(decoded, " \t\r\n")
	if len(stamp) < 20 || stamp[10] != 'T' {
		return false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18} {
		if stamp[i] < '0' || stamp[i] > '9' {
			return false
		}
	}
	endTime := 19
	if stamp[endTime] == '.' {
		endTime++
		for endTime < len(stamp) && stamp[endTime] >= '0' && stamp[endTime] <= '9' {
			endTime++
		}
		if endTime == 20 {
			return false
		}
	}
	zone := stamp[endTime:]
	if zone != "Z" {
		if len(zone) != 6 || (zone[0] != '+' && zone[0] != '-') || zone[3] != ':' {
			return false
		}
		hour, minute := zone[1:3], zone[4:6]
		if hour < "00" || hour > "23" || minute < "00" || minute > "59" ||
			hour[1] < '0' || hour[1] > '9' || minute[1] < '0' || minute[1] > '9' {
			return false
		}
	}
	leap := stamp[17:19] == "60"
	if leap {
		stamp = stamp[:17] + "59" + stamp[19:]
	}
	parsed, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return false
	}
	if leap {
		utc := parsed.UTC()
		return utc.Hour() == 23 && utc.Minute() == 59 && utc.Add(time.Second).Day() == 1
	}
	return true
}
