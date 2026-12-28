package dialogevent

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/xmltree"
)

const (
	xmlNamespace   = "http://www.w3.org/XML/1998/namespace"
	xmlnsNamespace = "http://www.w3.org/2000/xmlns/"
	dialogSpace    = 1
	xmlSpace       = 2
)

type dialogNames struct {
	bindings   map[string]int
	namespaces map[string]int
	names      map[*xmltree.Element]string
}

type dialogBinding struct {
	prefix string
	old    int
	had    bool
}

func dialogElementNames(root *xmltree.Element) (map[*xmltree.Element]string, error) {
	names := dialogNames{
		bindings:   map[string]int{"xml": xmlSpace},
		namespaces: map[string]int{"": 0, Namespace: dialogSpace, xmlNamespace: xmlSpace},
		names:      make(map[*xmltree.Element]string),
	}
	if err := names.visit(root); err != nil {
		return nil, err
	}
	return names.names, nil
}

func (n *dialogNames) visit(element *xmltree.Element) error {
	attributes := element.Attributes()
	var bindings []dialogBinding
	for _, attribute := range attributes {
		prefix, local, ok := splitDialogQName(attribute.Name)
		if !ok {
			return fmt.Errorf("%w: malformed attribute name", ErrInvalidDocument)
		}
		if prefix == "xmlns" || prefix == "" && local == "xmlns" {
			declared := ""
			if prefix == "xmlns" {
				declared = local
			}
			uri := decodeDialogXML(attribute.Value, true)
			if declared == "xmlns" || uri == xmlnsNamespace || (declared == "xml") != (uri == xmlNamespace) || declared != "" && uri == "" {
				return fmt.Errorf("%w: invalid namespace declaration", ErrInvalidDocument)
			}
			space, exists := n.namespaces[uri]
			if !exists {
				space = len(n.namespaces)
				n.namespaces[uri] = space
			}
			old, had := n.bindings[declared]
			bindings = append(bindings, dialogBinding{prefix: declared, old: old, had: had})
			n.bindings[declared] = space
		}
	}
	defer func() {
		for i := len(bindings) - 1; i >= 0; i-- {
			b := bindings[i]
			if b.had {
				n.bindings[b.prefix] = b.old
			} else {
				delete(n.bindings, b.prefix)
			}
		}
	}()
	prefix, local, ok := splitDialogQName(element.Name)
	space := n.bindings[prefix]
	if !ok || prefix == "xmlns" || prefix != "" && space == 0 {
		return fmt.Errorf("%w: invalid element namespace", ErrInvalidDocument)
	}
	if space == dialogSpace {
		n.names[element] = local
	}
	if err := n.checkAttributes(attributes); err != nil {
		return err
	}
	for _, child := range element.Children() {
		if err := n.visit(child); err != nil {
			return err
		}
	}
	return nil
}

func (n *dialogNames) checkAttributes(attributes []*xmltree.Attribute) error {
	type expandedName struct {
		space int
		local string
	}
	var seen map[expandedName]struct{}
	for _, attribute := range attributes {
		// Unqualified names and declarations are already unique lexically.
		prefix, local, qualified := bytes.Cut(attribute.Name, []byte(":"))
		if !qualified || string(prefix) == "xmlns" {
			continue
		}
		space := n.bindings[string(prefix)]
		if space == 0 {
			return fmt.Errorf("%w: undeclared attribute prefix", ErrInvalidDocument)
		}
		name := expandedName{space: space, local: string(local)}
		if _, exists := seen[name]; exists {
			return fmt.Errorf("%w: repeated expanded attribute name", ErrInvalidDocument)
		}
		if seen == nil {
			seen = make(map[expandedName]struct{})
		}
		seen[name] = struct{}{}
	}
	return nil
}

func splitDialogQName(name []byte) (prefix, local string, ok bool) {
	first, rest, qualified := bytes.Cut(name, []byte(":"))
	if !qualified {
		return "", string(first), len(first) != 0
	}
	if len(first) == 0 || len(rest) == 0 || bytes.IndexByte(rest, ':') >= 0 {
		return "", "", false
	}
	// The bounded lexical parser checked Name characters. A QName also
	// requires the local part to start with a NameStartChar.
	firstLocal, width := utf8.DecodeRune(rest)
	if firstLocal < utf8.RuneSelf {
		if (firstLocal < 'A' || firstLocal > 'Z') && (firstLocal < 'a' || firstLocal > 'z') && firstLocal != '_' {
			return "", "", false
		}
	} else if _, err := xmltree.NewElement(rest[:width]); err != nil {
		return "", "", false
	}
	return string(first), string(rest), true
}

// xmltree validates character references before projecting lexical values.
// Normalize literal line breaks as required by XML 1.0, then apply the
// additional attribute whitespace normalization without changing references.
func decodeDialogXML(raw []byte, attribute bool) string {
	changes := "&\r"
	if attribute {
		changes += "\n\t"
	}
	index := bytes.IndexAny(raw, changes)
	if index < 0 {
		return string(raw)
	}
	var result strings.Builder
	result.Grow(len(raw))
	for index >= 0 {
		result.Write(raw[:index])
		marker := raw[index]
		raw = raw[index+1:]
		switch marker {
		case '&':
			var reference []byte
			reference, raw, _ = bytes.Cut(raw, []byte(";"))
			result.WriteRune(dialogReference(reference))
		case '\r':
			if len(raw) != 0 && raw[0] == '\n' {
				raw = raw[1:]
			}
			if attribute {
				result.WriteByte(' ')
			} else {
				result.WriteByte('\n')
			}
		default:
			result.WriteByte(' ')
		}
		index = bytes.IndexAny(raw, changes)
	}
	result.Write(raw)
	return result.String()
}

func dialogReference(reference []byte) rune {
	switch string(reference) {
	case "amp":
		return '&'
	case "lt":
		return '<'
	case "gt":
		return '>'
	case "apos":
		return '\''
	case "quot":
		return '"'
	}
	digits, base := reference[1:], 10
	if digits[0] == 'x' {
		digits, base = digits[1:], 16
	}
	number, _ := strconv.ParseUint(string(digits), base, 32)
	return rune(number)
}
