package presence

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/sipforge/sipforge-go/xmltree"
)

const (
	// PIDFNamespace is the presence vocabulary's XML namespace.
	PIDFNamespace = "urn:ietf:params:xml:ns:pidf"
	// PIDFMediaType is the media type of a full presence document.
	PIDFMediaType = "application/pidf+xml"
)

// ErrInvalidPIDF identifies malformed documents or invalid field values.
var ErrInvalidPIDF = errors.New("invalid PIDF document")

// PIDFDocument is an ordered lexical presence document. A parsed document
// and its field views borrow the original input. Keep those bytes stable
// while using the document. Serialize edits with all other use.
type PIDFDocument struct {
	root *xmltree.Element
}

// PIDFTuple is a view of one tuple in a PIDF document. Its lexical fields
// have the same lifetime and concurrency rules as the document.
type PIDFTuple struct {
	document *PIDFDocument
	element  *xmltree.Element
}

// NewPIDF constructs an owned, empty presence document for entity.
func NewPIDF(entity string) (*PIDFDocument, error) {
	if !validPIDFURI(entity) {
		return nil, fmt.Errorf("%w: invalid entity URI", ErrInvalidPIDF)
	}
	value, err := escapePIDFText(entity)
	if err != nil {
		return nil, err
	}
	root, _ := xmltree.NewElement([]byte("presence"))
	if err := root.AppendAttribute(&xmltree.Attribute{Name: []byte("xmlns"), Value: []byte(PIDFNamespace)}); err != nil {
		return nil, err
	}
	if err := root.AppendAttribute(&xmltree.Attribute{Name: []byte("entity"), Value: value}); err != nil {
		return nil, err
	}
	return &PIDFDocument{root: root}, nil
}

// ParsePIDF validates a counted UTF-8 presence document and borrows its
// lexical storage. The returned document preserves unknown extension nodes.
func ParsePIDF(input []byte) (*PIDFDocument, error) {
	root, err := xmltree.ParseWithOptions(input, xmltree.ParseOptions{CaseSensitiveEndTags: true})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, err)
	}
	if err := validatePIDFTree(root, false); err != nil {
		return nil, err
	}
	return &PIDFDocument{root: root}, nil
}

// Root exposes the lexical XML root, including foreign extension nodes.
func (d *PIDFDocument) Root() *xmltree.Element {
	if d == nil {
		return nil
	}
	return d.root
}

// Entity borrows the lexical presentity URI attribute.
func (d *PIDFDocument) Entity() []byte {
	return pidfAttributeValue(d.Root(), "entity")
}

// Clone copies the whole document, including its lexical fields and extensions.
func (d *PIDFDocument) Clone() *PIDFDocument {
	if d.Root() == nil {
		return nil
	}
	return &PIDFDocument{root: d.root.Clone()}
}

// MarshalTo writes an ordered UTF-8 document with an XML declaration. The
// destination must be separate from the tree's backing bytes. It returns
// io.ErrShortBuffer if dst cannot hold the document.
func (d *PIDFDocument) MarshalTo(dst []byte) (int, error) {
	root := d.Root()
	if root == nil {
		return 0, ErrInvalidPIDF
	}
	size, err := root.EncodedSize(true)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrInvalidPIDF, err)
	}
	if size > xmltree.MaxInputBytes {
		return 0, fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
	}
	if err := validatePIDFTree(root, true); err != nil {
		return 0, err
	}
	if err := d.validateRichIDs(); err != nil {
		return 0, err
	}
	if len(dst) < size {
		return 0, io.ErrShortBuffer
	}
	ordered, err := orderedPIDFElement(root, pidfPresence, pidfAncestorScope(root))
	if err != nil {
		return 0, err
	}
	return ordered.MarshalTo(dst, true)
}

// Tuples returns views of the direct PIDF tuples in their current order.
func (d *PIDFDocument) Tuples() []*PIDFTuple {
	var tuples []*PIDFTuple
	scope := pidfAncestorScope(d.Root())
	for _, child := range d.Root().Children() {
		if scope.elementKind(child) == pidfTuple {
			tuples = append(tuples, &PIDFTuple{document: d, element: child})
		}
	}
	return tuples
}

// FindTuple finds a tuple by its decoded XML ID.
func (d *PIDFDocument) FindTuple(id string) *PIDFTuple {
	if d.Root() == nil {
		return nil
	}
	child := d.findTuple(id, nil)
	if child == nil {
		return nil
	}
	return &PIDFTuple{document: d, element: child}
}

func (d *PIDFDocument) findTuple(id string, except *xmltree.Element) *xmltree.Element {
	scope := pidfAncestorScope(d.root)
	for _, child := range d.root.Children() {
		if child == except || scope.elementKind(child) != pidfTuple {
			continue
		}
		value, err := decodePIDFText(pidfAttributeValue(child, "id"))
		if err == nil && value == id {
			return child
		}
	}
	return nil
}

// AddTuple inserts a tuple with a unique XML ID and closed basic status.
func (d *PIDFDocument) AddTuple(id string) (*PIDFTuple, error) {
	if d.Root() == nil || !validPIDFId(id) || d.findTuple(id, nil) != nil ||
		richIDInUse(d.root, pidfAncestorScope(d.root), id) {
		return nil, fmt.Errorf("%w: invalid or duplicate tuple ID", ErrInvalidPIDF)
	}
	tuple, err := d.makeTuple(id)
	if err != nil {
		return nil, err
	}
	if err := insertPIDFChild(d.root, tuple.element, pidfPresence, pidfTuple); err != nil {
		return nil, err
	}
	return tuple, nil
}

// appendPIDFTuple is used by a builder that has validated unique IDs and
// emits all tuples before notes and extensions.
func (d *PIDFDocument) appendPIDFTuple(id string) (*PIDFTuple, error) {
	tuple, err := d.makeTuple(id)
	if err != nil {
		return nil, err
	}
	if err := d.root.AppendChild(tuple.element); err != nil {
		return nil, err
	}
	return tuple, nil
}

func (d *PIDFDocument) makeTuple(id string) (*PIDFTuple, error) {
	node, err := newPIDFChild(d.root, "tuple")
	if err != nil {
		return nil, err
	}
	if err := node.AppendAttribute(&xmltree.Attribute{Name: []byte("id"), Value: []byte(id)}); err != nil {
		return nil, err
	}
	tuple := &PIDFTuple{document: d, element: node}
	if err := tuple.SetBasic(false); err != nil {
		return nil, err
	}
	return tuple, nil
}

// RemoveTuple detaches a tuple belonging to this document.
func (d *PIDFDocument) RemoveTuple(tuple *PIDFTuple) bool {
	return d.Root() != nil && tuple != nil && tuple.document == d && d.root.RemoveChild(tuple.element)
}

// Notes returns the document's direct PIDF notes, excluding tuple notes.
func (d *PIDFDocument) Notes() []*xmltree.Element {
	return pidfNotes(d.Root())
}

// AddNote adds a presentity note with optional XML language.
func (d *PIDFDocument) AddNote(text, lang string) (*xmltree.Element, error) {
	return addPIDFNote(d.Root(), pidfPresence, text, lang)
}

func orderedPIDFElement(source *xmltree.Element, kind pidfKind, scope *pidfScope) (*xmltree.Element, error) {
	if kind != pidfPresence && kind != pidfTuple && kind != pidfStatus {
		return source.Clone(), nil
	}
	node, err := xmltree.NewElement(source.Name)
	if err != nil {
		return nil, err
	}
	node.Content = bytes.Clone(source.Content)
	for _, attribute := range source.Attributes() {
		cloned := &xmltree.Attribute{Name: bytes.Clone(attribute.Name), Value: bytes.Clone(attribute.Value)}
		if err := node.AppendAttribute(cloned); err != nil {
			return nil, err
		}
	}
	var groups [5][]*xmltree.Element
	for _, child := range source.Children() {
		childScope := scope.child(child)
		childKind := childScope.kind(child)
		ordered, err := orderedPIDFElement(child, childKind, childScope)
		if err != nil {
			return nil, err
		}
		rank := pidfRank(kind, childKind)
		groups[rank] = append(groups[rank], ordered)
	}
	for _, group := range groups {
		for _, child := range group {
			if err := node.AppendChild(child); err != nil {
				return nil, err
			}
		}
	}
	return node, nil
}
