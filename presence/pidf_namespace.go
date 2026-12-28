package presence

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/sipforge/sipforge-go/xmltree"
)

const (
	xmlNamespace   = "http://www.w3.org/XML/1998/namespace"
	xmlnsNamespace = "http://www.w3.org/2000/xmlns/"
)

type pidfKind uint8

const (
	pidfUnrecognized pidfKind = iota
	pidfForeign
	pidfPresence
	pidfTuple
	pidfStatus
	pidfBasic
	pidfContact
	pidfNote
	pidfTimestamp
)

type pidfQName struct{ space, local string }

func (name pidfQName) kind() pidfKind {
	if name.space != PIDFNamespace {
		return pidfForeign
	}
	return pidfLocalKind(name.local)
}

func pidfLocalKind(name string) pidfKind {
	switch name {
	case "presence":
		return pidfPresence
	case "tuple":
		return pidfTuple
	case "status":
		return pidfStatus
	case "basic":
		return pidfBasic
	case "contact":
		return pidfContact
	case "note":
		return pidfNote
	case "timestamp":
		return pidfTimestamp
	}
	return pidfUnrecognized
}

type pidfScope struct {
	parent   *pidfScope
	bindings map[string]string
}

// Ancestors are ordered from the immediate parent outward. Resolve them
// once per traversal because callers may edit declarations through Root.
func pidfAncestorScope(outer ...*xmltree.Element) *pidfScope {
	var scope *pidfScope
	for i := len(outer) - 1; i >= 0; i-- {
		scope = scope.child(outer[i])
	}
	return scope
}

func (scope *pidfScope) child(node *xmltree.Element) *pidfScope {
	var bindings map[string]string
	for _, attribute := range node.Attributes() {
		prefix, declared := pidfDeclaration(attribute.Name)
		if !declared {
			continue
		}
		if bindings == nil {
			bindings = make(map[string]string)
		}
		uri, _ := decodePIDFText(attribute.Value)
		bindings[prefix] = uri
	}
	if bindings == nil {
		return scope
	}
	return &pidfScope{parent: scope, bindings: bindings}
}

func (scope *pidfScope) elementKind(node *xmltree.Element) pidfKind {
	return scope.child(node).kind(node)
}

func (scope *pidfScope) kind(node *xmltree.Element) pidfKind {
	if node == nil {
		return pidfUnrecognized
	}
	prefix, local, ok := splitPIDFQName(node.Name)
	if !ok {
		return pidfUnrecognized
	}
	if prefix == "xml" {
		return pidfForeign
	}
	for current := scope; current != nil; current = current.parent {
		if uri, present := current.bindings[prefix]; present {
			return pidfQName{space: uri, local: local}.kind()
		}
	}
	return pidfForeign
}

func splitPIDFQName(name []byte) (prefix, local string, ok bool) {
	first, rest, qualified := bytes.Cut(name, []byte(":"))
	if !qualified {
		return "", string(first), len(first) != 0
	}
	if len(first) == 0 || !validPIDFId(string(rest)) {
		return "", "", false
	}
	return string(first), string(rest), true
}

func validPIDFId(id string) bool {
	if strings.ContainsRune(id, ':') {
		return false
	}
	_, err := xmltree.NewElement([]byte(id))
	return err == nil
}

func findPIDFAttribute(node *xmltree.Element, name string) *xmltree.Attribute {
	for _, attribute := range node.Attributes() {
		if string(attribute.Name) == name {
			return attribute
		}
	}
	return nil
}

func pidfAttributeValue(node *xmltree.Element, name string) []byte {
	if attribute := findPIDFAttribute(node, name); attribute != nil {
		return attribute.Value
	}
	return nil
}

func newPIDFChild(parent *xmltree.Element, local string) (*xmltree.Element, error) {
	if parent == nil {
		return nil, ErrInvalidPIDF
	}
	prefix, _, ok := splitPIDFQName(parent.Name)
	if !ok {
		return nil, ErrInvalidPIDF
	}
	if prefix != "" {
		local = prefix + ":" + local
	}
	return xmltree.NewElement([]byte(local))
}

func pidfRank(parent, child pidfKind) int {
	switch parent {
	case pidfPresence:
		switch child {
		case pidfTuple:
			return 0
		case pidfNote:
			return 1
		default:
			return 2
		}
	case pidfTuple:
		switch child {
		case pidfStatus:
			return 0
		case pidfContact:
			return 2
		case pidfNote:
			return 3
		case pidfTimestamp:
			return 4
		default:
			return 1
		}
	case pidfStatus:
		if child != pidfBasic {
			return 1
		}
	}
	return 0
}

func insertPIDFChild(parent, child *xmltree.Element, parentKind, childKind pidfKind, outer ...*xmltree.Element) error {
	children := parent.Children()
	firstGreater, lastPeer := len(children), -1
	want := pidfRank(parentKind, childKind)
	scope := pidfAncestorScope(outer...).child(parent)
	for i, existing := range children {
		rank := pidfRank(parentKind, scope.elementKind(existing))
		if rank == want {
			lastPeer = i
		}
		if rank > want && firstGreater == len(children) {
			firstGreater = i
		}
	}
	if lastPeer >= 0 {
		return parent.InsertChild(lastPeer+1, child)
	}
	return parent.InsertChild(firstGreater, child)
}

type namespaceID uint32

const (
	noNamespaceID namespaceID = iota
	pidfNamespaceID
	xmlNamespaceID
)

type pidfExpandedName struct {
	namespace namespaceID
	local     string
}

func (name pidfExpandedName) kind() pidfKind {
	if name.namespace != pidfNamespaceID {
		return pidfForeign
	}
	return pidfLocalKind(name.local)
}

type pidfValidator struct {
	bindings   map[string]namespaceID
	namespaces map[string]namespaceID
	ids        map[string]struct{}
	elements   int
	attributes int
	outgoing   bool
}

func validatePIDFTree(root *xmltree.Element, outgoing bool) error {
	v := &pidfValidator{
		bindings: map[string]namespaceID{"xml": xmlNamespaceID},
		namespaces: map[string]namespaceID{
			"": noNamespaceID, PIDFNamespace: pidfNamespaceID, xmlNamespace: xmlNamespaceID,
		},
		ids:      make(map[string]struct{}),
		outgoing: outgoing,
	}
	_, err := v.element(root, pidfUnrecognized)
	return err
}

type pidfBinding struct {
	prefix string
	old    namespaceID
	had    bool
}

func (v *pidfValidator) namespaceID(uri string) namespaceID {
	if id, ok := v.namespaces[uri]; ok {
		return id
	}
	id := namespaceID(len(v.namespaces))
	v.namespaces[uri] = id
	return id
}

func (v *pidfValidator) element(node *xmltree.Element, parent pidfKind) (pidfKind, error) {
	v.elements++
	if v.elements > xmltree.MaxInputElements {
		return 0, fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
	}
	attributes := node.Attributes()
	v.attributes += len(attributes)
	if v.attributes > xmltree.MaxInputAttributes {
		return 0, fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
	}
	var saved []pidfBinding
	defer func() {
		for _, binding := range saved {
			if binding.had {
				v.bindings[binding.prefix] = binding.old
			} else {
				delete(v.bindings, binding.prefix)
			}
		}
	}()
	for _, attribute := range attributes {
		prefix, declared := pidfDeclaration(attribute.Name)
		if !declared {
			continue
		}
		uri, err := decodePIDFText(attribute.Value)
		if err != nil || prefix == "xmlns" || uri == xmlnsNamespace ||
			(prefix == "" && string(attribute.Name) != "xmlns") ||
			(prefix == "xml") != (uri == xmlNamespace) ||
			(prefix != "" && (!validPIDFId(prefix) || uri == "")) {
			return 0, fmt.Errorf("%w: invalid namespace declaration %q", ErrInvalidPIDF, attribute.Name)
		}
		if v.outgoing && uri != "" && (strings.ContainsRune(uri, '#') || pidfAbsoluteURIScheme(uri) == "") {
			return 0, fmt.Errorf("%w: invalid namespace URI %q", ErrInvalidPIDF, uri)
		}
		old, had := v.bindings[prefix]
		saved = append(saved, pidfBinding{prefix, old, had})
		v.bindings[prefix] = v.namespaceID(uri)
	}
	expanded, err := v.expand(node.Name, false)
	if err != nil {
		return 0, err
	}
	if err := v.attributeNames(attributes); err != nil {
		return 0, err
	}
	kind := expanded.kind()
	if parent == pidfForeign {
		kind = pidfForeign
	} else {
		placement := kind
		if kind == pidfUnrecognized && parent != pidfUnrecognized {
			placement = pidfForeign
		}
		if !pidfChildAllowed(parent, placement) || placement == pidfForeign && expanded.namespace == noNamespaceID {
			return 0, fmt.Errorf("%w: unexpected element %q", ErrInvalidPIDF, node.Name)
		}
	}
	if err := v.content(node, kind); err != nil {
		return 0, err
	}
	var seen [pidfTimestamp + 1]int
	childParent := kind
	if kind == pidfUnrecognized {
		childParent = pidfForeign
	}
	for _, child := range node.Children() {
		childKind, err := v.element(child, childParent)
		if err != nil {
			return 0, err
		}
		seen[childKind]++
	}
	switch kind {
	case pidfTuple:
		if seen[pidfStatus] != 1 || seen[pidfContact] > 1 || seen[pidfTimestamp] > 1 {
			return 0, fmt.Errorf("%w: invalid tuple child cardinality", ErrInvalidPIDF)
		}
	case pidfStatus:
		values := seen[pidfBasic] + seen[pidfForeign]
		if !v.outgoing {
			values += seen[pidfUnrecognized]
		}
		if seen[pidfBasic] > 1 || values == 0 {
			return 0, fmt.Errorf("%w: invalid status values", ErrInvalidPIDF)
		}
	}
	return kind, nil
}

func pidfDeclaration(name []byte) (string, bool) {
	if bytes.Equal(name, []byte("xmlns")) {
		return "", true
	}
	if prefix, ok := bytes.CutPrefix(name, []byte("xmlns:")); ok {
		return string(prefix), true
	}
	return "", false
}

func (v *pidfValidator) expand(name []byte, attribute bool) (pidfExpandedName, error) {
	prefix, local, ok := splitPIDFQName(name)
	if !ok {
		return pidfExpandedName{}, fmt.Errorf("%w: invalid qualified name %q", ErrInvalidPIDF, name)
	}
	if attribute && prefix == "" {
		return pidfExpandedName{local: local}, nil
	}
	namespace := v.bindings[prefix]
	if prefix != "" && namespace == noNamespaceID {
		return pidfExpandedName{}, fmt.Errorf("%w: unbound namespace prefix %q", ErrInvalidPIDF, prefix)
	}
	return pidfExpandedName{namespace: namespace, local: local}, nil
}

func (v *pidfValidator) attributeNames(attributes []*xmltree.Attribute) error {
	var seen map[pidfExpandedName]struct{}
	if len(attributes) > 1 {
		seen = make(map[pidfExpandedName]struct{}, len(attributes))
	}
	for _, attribute := range attributes {
		if _, ok := pidfDeclaration(attribute.Name); ok {
			continue
		}
		name, err := v.expand(attribute.Name, true)
		if err != nil {
			return err
		}
		if seen != nil {
			if _, duplicate := seen[name]; duplicate {
				return fmt.Errorf("%w: duplicate expanded attribute %q", ErrInvalidPIDF, attribute.Name)
			}
			seen[name] = struct{}{}
		}
	}
	return nil
}

func pidfChildAllowed(parent, child pidfKind) bool {
	switch parent {
	case pidfUnrecognized:
		return child == pidfPresence
	case pidfPresence:
		return child == pidfTuple || child == pidfNote || child == pidfForeign
	case pidfTuple:
		return child == pidfStatus || child == pidfContact || child == pidfNote || child == pidfTimestamp || child == pidfForeign
	case pidfStatus:
		return child == pidfBasic || child == pidfForeign
	default:
		return false
	}
}

func (v *pidfValidator) content(node *xmltree.Element, kind pidfKind) error {
	switch kind {
	case pidfPresence:
		if !validPIDFLexicalURI(pidfAttributeValue(node, "entity")) {
			return fmt.Errorf("%w: invalid entity URI", ErrInvalidPIDF)
		}
	case pidfTuple:
		id, err := decodePIDFText(pidfAttributeValue(node, "id"))
		if err != nil || !validPIDFId(id) {
			return fmt.Errorf("%w: invalid tuple ID", ErrInvalidPIDF)
		}
		if _, duplicate := v.ids[id]; duplicate {
			return fmt.Errorf("%w: duplicate tuple ID %q", ErrInvalidPIDF, id)
		}
		v.ids[id] = struct{}{}
	case pidfBasic:
		if _, valid := pidfBasicValue(node.Content); !valid {
			return fmt.Errorf("%w: invalid basic status", ErrInvalidPIDF)
		}
	case pidfContact:
		priority := findPIDFAttribute(node, "priority")
		if !validPIDFLexicalURI(node.Content) || v.outgoing && priority != nil && !validPIDFPriority(priority.Value) {
			return fmt.Errorf("%w: invalid contact address or priority", ErrInvalidPIDF)
		}
	case pidfTimestamp:
		if !validPIDFTimestamp(node.Content) {
			return fmt.Errorf("%w: invalid timestamp", ErrInvalidPIDF)
		}
	}
	if (kind == pidfPresence || kind == pidfTuple || kind == pidfStatus) && len(bytes.TrimSpace(node.Content)) != 0 {
		return fmt.Errorf("%w: unexpected text in %q", ErrInvalidPIDF, node.Name)
	}
	return nil
}
