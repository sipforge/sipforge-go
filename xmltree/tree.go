// Package xmltree provides an ordered lexical XML tree. Parsed names,
// attribute values and text borrow ranges of the input. Copy a tree with
// Clone to edit it independently of its source. Use trees and their input
// only while no goroutine is modifying them.
package xmltree

import (
	"bytes"
	"errors"
	"slices"
)

var (
	// ErrInvalidXML identifies malformed or unsupported lexical XML.
	ErrInvalidXML = errors.New("invalid lexical XML")
	// ErrLimit identifies XML input or output exceeding a resource bound.
	ErrLimit = errors.New("XML resource limit exceeded")
	// ErrTreeState identifies an invalid tree attachment.
	ErrTreeState = errors.New("invalid XML tree attachment")
)

// Element holds an XML name, ordinary leaf content and ordered children
// and attributes. Parsed fields borrow the input, while constructed and
// cloned fields have independent storage. A tree may be read concurrently
// when its structure and all backing bytes remain stable. Do not copy an
// Element after use. Clone returns an independent tree.
type Element struct {
	Name    []byte
	Content []byte

	attributes []*Attribute
	children   []*Element
	parent     *Element
}

// Attribute holds its lexical name and value. Parsed fields borrow the input.
// A constructed or cloned attribute owns its bytes. Do not copy an
// Attribute after attaching it.
type Attribute struct {
	Name  []byte
	Value []byte

	owner *Element
}

// NewElement copies a valid XML name and returns a detached empty element.
func NewElement(name []byte) (*Element, error) {
	if !validXMLName(name) {
		return nil, ErrInvalidXML
	}
	return &Element{Name: bytes.Clone(name)}, nil
}

// NewAttribute copies the valid XML name and the counted value. MarshalTo
// checks that the value is valid in a quoted lexical attribute.
func NewAttribute(name, value []byte) (*Attribute, error) {
	if !validXMLName(name) {
		return nil, ErrInvalidXML
	}
	return &Attribute{Name: bytes.Clone(name), Value: bytes.Clone(value)}, nil
}

// AppendChild adds a detached child after the last child. A child belongs
// to one parent. Appending an ancestor would form a cycle and is rejected.
func (e *Element) AppendChild(child *Element) error {
	if e == nil {
		return ErrTreeState
	}
	return e.InsertChild(len(e.children), child)
}

// InsertChild attaches a detached child at the given zero-based index.
// Inserting at the number of children appends. A failed insertion leaves
// both trees unchanged.
func (e *Element) InsertChild(index int, child *Element) error {
	if e == nil || index < 0 || index > len(e.children) || child == nil || child.parent != nil {
		return ErrTreeState
	}
	for ancestor := e; ancestor != nil; ancestor = ancestor.parent {
		if ancestor == child {
			return ErrTreeState
		}
	}
	child.parent = e
	e.children = slices.Insert(e.children, index, child)
	return nil
}

// RemoveChild detaches a direct child and preserves the order of its siblings.
// It returns false when child does not belong to e.
func (e *Element) RemoveChild(child *Element) bool {
	if e == nil || child == nil || child.parent != e {
		return false
	}
	index := slices.Index(e.children, child)
	if index < 0 {
		return false
	}
	e.children = slices.Delete(e.children, index, index+1)
	child.parent = nil
	return true
}

// AppendAttribute adds a detached attribute after the last attribute.
func (e *Element) AppendAttribute(attribute *Attribute) error {
	if e == nil || attribute == nil || attribute.owner != nil {
		return ErrTreeState
	}
	attribute.owner = e
	e.attributes = append(e.attributes, attribute)
	return nil
}

// RemoveAttribute detaches an attribute and preserves the order of the rest.
// It returns false when attribute does not belong to e.
func (e *Element) RemoveAttribute(attribute *Attribute) bool {
	if e == nil || attribute == nil || attribute.owner != e {
		return false
	}
	index := slices.Index(e.attributes, attribute)
	if index < 0 {
		return false
	}
	e.attributes = slices.Delete(e.attributes, index, index+1)
	attribute.owner = nil
	return true
}

// Children returns the existing direct children in sibling order. The
// returned slice is independent of the element's structural storage.
func (e *Element) Children() []*Element {
	if e == nil {
		return nil
	}
	return slices.Clone(e.children)
}

// Attributes returns the existing attributes in their stored order. The
// returned slice is independent of the element's structural storage.
func (e *Element) Attributes() []*Attribute {
	if e == nil {
		return nil
	}
	return slices.Clone(e.attributes)
}

// Clone copies this element, its attributes and descendants. The returned
// tree is detached and all of its counted fields are independently editable.
func (e *Element) Clone() *Element {
	if e == nil {
		return nil
	}
	type pair struct{ source, copy *Element }
	root := &Element{}
	pending := []pair{{source: e, copy: root}}
	for len(pending) > 0 {
		last := len(pending) - 1
		current := pending[last]
		pending[last] = pair{}
		pending = pending[:last]
		current.copy.Name = bytes.Clone(current.source.Name)
		current.copy.Content = bytes.Clone(current.source.Content)
		for _, attribute := range current.source.attributes {
			current.copy.attributes = append(current.copy.attributes, &Attribute{
				Name: bytes.Clone(attribute.Name), Value: bytes.Clone(attribute.Value), owner: current.copy,
			})
		}
		for _, child := range current.source.children {
			next := &Element{parent: current.copy}
			current.copy.children = append(current.copy.children, next)
			pending = append(pending, pair{source: child, copy: next})
		}
	}
	return root
}

// FindChild returns the first matching direct child in order. A nil name
// permits any name. A non-nil predicate runs synchronously on eligible
// children and may capture caller data. The predicate must leave the tree
// structure unchanged through the call.
func (e *Element) FindChild(name []byte, accept func(*Element) bool) *Element {
	if e == nil {
		return nil
	}
	for _, child := range e.children {
		if (name == nil || equalASCII(child.Name, name)) && (accept == nil || accept(child)) {
			return child
		}
	}
	return nil
}

// FindAttribute returns the first attribute matching the given name and
// optional value, using ASCII case folding. A nil value permits any value
// and a non-nil empty slice matches only an empty value.
func (e *Element) FindAttribute(name, value []byte) *Attribute {
	if e == nil {
		return nil
	}
	for _, attribute := range e.attributes {
		if equalASCII(attribute.Name, name) && (value == nil || equalASCII(attribute.Value, value)) {
			return attribute
		}
	}
	return nil
}

// NextSibling returns the first matching child after current. Current must
// be a child of e. A nil name permits any following sibling.
func (e *Element) NextSibling(current *Element, name []byte) *Element {
	if e == nil || current == nil || current.parent != e {
		return nil
	}
	index := slices.Index(e.children, current)
	if index < 0 {
		return nil
	}
	for _, child := range e.children[index+1:] {
		if name == nil || equalASCII(child.Name, name) {
			return child
		}
	}
	return nil
}

func equalASCII(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i, first := range a {
		if foldASCII(first) != foldASCII(b[i]) {
			return false
		}
	}
	return true
}

func foldASCII(value byte) byte {
	if value >= 'A' && value <= 'Z' {
		return value + 'a' - 'A'
	}
	return value
}
