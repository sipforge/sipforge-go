package presence

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/xmltree"
)

// XPIDFMediaType is the media type of the legacy XML presence profile.
const XPIDFMediaType = "application/xpidf+xml"

// ErrInvalidXPIDF identifies malformed documents or invalid profile fields.
var ErrInvalidXPIDF = errors.New("invalid XPIDF document")

// XPIDFDocument is an ordered lexical document for the legacy presence
// profile. Parsed fields borrow the input. Keep it stable while using the
// document and serialize edits with all other use.
type XPIDFDocument struct {
	root *xmltree.Element
}

// NewXPIDF creates an owned document with one open address and a generated
// atom ID. It derives the presentity URI from the supplied SIP or SIPS
// address by setting its method parameter to SUBSCRIBE.
func NewXPIDF(uri string) (*XPIDFDocument, error) {
	presentity, err := xpidfSubscribeURI(uri)
	if err != nil {
		return nil, err
	}
	presentityValue, err := escapeXPIDFURI(presentity)
	if err != nil {
		return nil, err
	}
	addressValue, err := escapeXPIDFURI(uri)
	if err != nil {
		return nil, err
	}
	root, _ := xmltree.NewElement([]byte("presence"))
	atom := xpidfAttributedElement("atom", "atomid", []byte("atom-"+rand.Text()))
	address := xpidfAttributedElement("address", "uri", addressValue)
	// Each append attaches a new, detached element in the fixed XPIDF tree.
	_ = address.AppendChild(xpidfAttributedElement("status", "status", []byte("open")))
	_ = atom.AppendChild(address)
	_ = root.AppendChild(xpidfAttributedElement("presentity", "uri", presentityValue))
	_ = root.AppendChild(atom)
	return &XPIDFDocument{root: root}, nil
}

func xpidfAttributedElement(name, attribute string, lexical []byte) *xmltree.Element {
	// Callers supply fixed XML names and the new attribute has no owner.
	node, _ := xmltree.NewElement([]byte(name))
	_ = node.AppendAttribute(&xmltree.Attribute{Name: []byte(attribute), Value: lexical})
	return node
}

func xpidfSubscribeURI(value string) (string, error) {
	const subscriptionMethod = ";method=SUBSCRIBE"
	if len(value) > xmltree.MaxInputBytes {
		return "", fmt.Errorf("%w: %w", ErrInvalidXPIDF, xmltree.ErrLimit)
	}
	address, err := sip.ParseSIPURI([]byte(value), sip.SIPURIParseOptions{})
	if err != nil {
		return "", fmt.Errorf("%w: invalid SIP address: %w", ErrInvalidXPIDF, err)
	}
	decoded := address.Components()
	isMethod := func(parameter sip.SIPURIParameter) bool {
		return bytes.EqualFold(parameter.Name, []byte("method"))
	}
	index := slices.IndexFunc(decoded.Parameters, isMethod)
	if index >= 0 && slices.ContainsFunc(decoded.Parameters[index+1:], isMethod) {
		return "", fmt.Errorf("%w: duplicate SIP method parameter", ErrInvalidXPIDF)
	}

	// Native parsing established the userinfo boundary and parameter order.
	// Keep the spelling of the validated URI apart from the method row.
	hostStart := len(decoded.Scheme) + 1
	if decoded.User != nil {
		hostStart += strings.IndexByte(value[hostStart:], '@') + 1
	}
	headersStart := len(value)
	if at := strings.IndexByte(value[hostStart:], '?'); at >= 0 {
		headersStart = hostStart + at
	}
	start, end := headersStart, headersStart
	if index >= 0 {
		parameterStart := hostStart + strings.IndexByte(value[hostStart:headersStart], ';')
		row := parameterStart
		for raw := range strings.SplitSeq(value[parameterStart+1:headersStart], ";") {
			next := row + 1 + len(raw)
			if index == 0 {
				start, end = row, next
				break
			}
			row, index = next, index-1
		}
	}
	if len(value)-(end-start)+len(subscriptionMethod) > xmltree.MaxInputBytes {
		return "", fmt.Errorf("%w: %w", ErrInvalidXPIDF, xmltree.ErrLimit)
	}
	return value[:start] + subscriptionMethod + value[end:], nil
}

func escapeXPIDFURI(value string) ([]byte, error) {
	if len(value) > xmltree.MaxInputBytes {
		return nil, fmt.Errorf("%w: %w", ErrInvalidXPIDF, xmltree.ErrLimit)
	}
	if !validPIDFURI(value) {
		return nil, fmt.Errorf("%w: invalid URI", ErrInvalidXPIDF)
	}
	escaped, err := escapePIDFText(value)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid XML URI: %v", ErrInvalidXPIDF, err) //nolint:errorlint // Keep the PIDF error identity private.
	}
	return escaped, nil
}

// ParseXPIDF validates the first supported presence record. Lexical fields
// borrow input; additional records remain available in the raw tree. The
// shared lexical XML profile applies, including its directive restrictions.
func ParseXPIDF(input []byte) (*XPIDFDocument, error) {
	root, err := xmltree.ParseWithOptions(input, xmltree.ParseOptions{CaseSensitiveEndTags: true})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidXPIDF, err)
	}
	document := &XPIDFDocument{root: root}
	if err := document.record().validate(); err != nil {
		return nil, err
	}
	return document, nil
}

// Root exposes the lexical XML root and all retained records.
func (d *XPIDFDocument) Root() *xmltree.Element {
	if d == nil {
		return nil
	}
	return d.root
}

// Clone copies the whole lexical document into independent storage.
func (d *XPIDFDocument) Clone() *XPIDFDocument {
	if d.Root() == nil {
		return nil
	}
	return &XPIDFDocument{root: d.root.Clone()}
}

// MarshalTo writes the document with a UTF-8 declaration, returning its
// exact byte count. The destination must be separate from the tree.
func (d *XPIDFDocument) MarshalTo(dst []byte) (int, error) {
	size, err := d.encodedSize()
	if err != nil {
		return 0, err
	}
	if len(dst) < size {
		return 0, io.ErrShortBuffer
	}
	return d.root.MarshalTo(dst, true)
}

func (d *XPIDFDocument) encodedSize() (int, error) {
	if err := d.record().validate(); err != nil {
		return 0, err
	}
	size, err := d.root.EncodedSize(true)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrInvalidXPIDF, err)
	}
	if size > xmltree.MaxInputBytes || !withinXPIDFTreeLimits(d.root) {
		return 0, fmt.Errorf("%w: %w", ErrInvalidXPIDF, xmltree.ErrLimit)
	}
	return size, nil
}

func withinXPIDFTreeLimits(root *xmltree.Element) bool {
	pending := []*xmltree.Element{root}
	elements, attributes := 1, 0
	for len(pending) > 0 {
		last := len(pending) - 1
		node := pending[last]
		pending[last] = nil
		pending = pending[:last]
		attributes += len(node.Attributes())
		children := node.Children()
		if attributes > xmltree.MaxInputAttributes || len(children) > xmltree.MaxInputElements-elements {
			return false
		}
		elements += len(children)
		pending = append(pending, children...)
	}
	return true
}

// PresentityURI borrows the first presentity's lexical URI attribute.
func (d *XPIDFDocument) PresentityURI() []byte {
	return xpidfLexical(d.record().presentity)
}

// AddressURI borrows the first address's lexical URI attribute.
func (d *XPIDFDocument) AddressURI() []byte {
	return xpidfLexical(d.record().address)
}

// AtomID borrows the first atom's lexical identifier.
func (d *XPIDFDocument) AtomID() []byte {
	return xpidfLexical(d.record().atomID)
}

// BasicOpen reports whether the first address has open status.
func (d *XPIDFDocument) BasicOpen() bool {
	status, err := decodePIDFText(xpidfLexical(d.record().status))
	return err == nil && status == "open"
}

// SetURI replaces the presentity and first address URIs with owned copies
// of uri. Both attributes are updated together after validation.
func (d *XPIDFDocument) SetURI(uri string) error {
	record := d.record()
	if record.presentity == nil || record.address == nil {
		return fmt.Errorf("%w: missing presentity or address URI", ErrInvalidXPIDF)
	}
	value, err := escapeXPIDFURI(uri)
	if err != nil {
		return err
	}
	record.presentity.Value, record.address.Value = value, bytes.Clone(value)
	return nil
}

// SetBasic updates the first address's availability.
func (d *XPIDFDocument) SetBasic(open bool) error {
	status := d.record().status
	if status == nil {
		return fmt.Errorf("%w: missing address status", ErrInvalidXPIDF)
	}
	if open {
		status.Value = []byte("open")
	} else {
		status.Value = []byte("closed")
	}
	return nil
}

type xpidfRecord struct {
	presentity, address, atomID, status *xmltree.Attribute
}

func (d *XPIDFDocument) record() xpidfRecord {
	root := d.Root()
	if !isXPIDFElement(root, "presence") {
		return xpidfRecord{}
	}
	presentity := xpidfChild(root, "presentity")
	atom := xpidfChild(root, "atom")
	address := xpidfChild(atom, "address")
	atomID := findPIDFAttribute(atom, "atomid")
	if atomID == nil {
		atomID = findPIDFAttribute(atom, "id")
	}
	return xpidfRecord{
		presentity: findPIDFAttribute(presentity, "uri"),
		address:    findPIDFAttribute(address, "uri"),
		atomID:     atomID,
		status:     findPIDFAttribute(xpidfChild(address, "status"), "status"),
	}
}

func (record xpidfRecord) validate() error {
	if !validPIDFLexicalURI(xpidfLexical(record.presentity)) {
		return fmt.Errorf("%w: missing or invalid presentity URI", ErrInvalidXPIDF)
	}
	if !validPIDFLexicalURI(xpidfLexical(record.address)) {
		return fmt.Errorf("%w: missing or invalid address URI", ErrInvalidXPIDF)
	}
	if id, err := decodePIDFText(xpidfLexical(record.atomID)); err != nil || strings.Trim(id, " \t\r\n") == "" {
		return fmt.Errorf("%w: missing atom identifier", ErrInvalidXPIDF)
	}
	status, err := decodePIDFText(xpidfLexical(record.status))
	if err != nil || (status != "open" && status != "closed" && status != "inuse") {
		return fmt.Errorf("%w: missing or invalid address status", ErrInvalidXPIDF)
	}
	return nil
}

func xpidfLexical(attribute *xmltree.Attribute) []byte {
	if attribute == nil {
		return nil
	}
	return attribute.Value
}

func xpidfChild(parent *xmltree.Element, name string) *xmltree.Element {
	for _, child := range parent.Children() {
		if isXPIDFElement(child, name) {
			return child
		}
	}
	return nil
}

func isXPIDFElement(node *xmltree.Element, name string) bool {
	// Every supported ancestor is also unqualified. A child either
	// inherits that empty namespace or supplies its own declaration.
	return node != nil && string(node.Name) == name && len(pidfAttributeValue(node, "xmlns")) == 0
}
