package message

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/xmltree"
)

const (
	compositionXMLNamespace   = "http://www.w3.org/XML/1998/namespace"
	compositionXMLNSNamespace = "http://www.w3.org/2000/xmlns/"
)

// RawToken preserves prefixes for exact end-tag matching. Resolve the
// current bindings separately and compare compact namespace IDs for each
// expanded attribute name.
func (p *compositionParser) startNamespace(element xml.StartElement) (int, error) {
	if !validCompositionQName(element.Name) || element.Name.Space == "xmlns" {
		return 0, compositionXMLSyntax("invalid element name")
	}
	type expandedName struct {
		space int
		local string
	}
	var seen map[expandedName]struct{}
	if len(element.Attr) > 1 {
		seen = make(map[expandedName]struct{}, len(element.Attr))
	}
	for _, attribute := range element.Attr {
		if !validCompositionQName(attribute.Name) {
			return 0, compositionXMLSyntax("invalid attribute name")
		}
		prefix, declared := compositionDeclaration(attribute.Name)
		if !declared {
			continue
		}
		name := expandedName{-1, prefix}
		if _, repeated := seen[name]; repeated {
			return 0, compositionXMLSyntax("duplicate namespace declaration")
		}
		if seen != nil {
			seen[name] = struct{}{}
		}
		if err := p.bindNamespace(prefix, attribute.Value); err != nil {
			return 0, err
		}
	}
	for _, attribute := range element.Attr {
		if _, declared := compositionDeclaration(attribute.Name); declared {
			continue
		}
		space := 0 // The default namespace applies only to element names.
		if prefix := attribute.Name.Space; prefix != "" {
			space = p.bindings[prefix]
			if space == 0 {
				return 0, compositionXMLSyntax("undeclared attribute prefix")
			}
		}
		name := expandedName{space, attribute.Name.Local}
		if _, repeated := seen[name]; repeated {
			return 0, compositionXMLSyntax("duplicate expanded attribute")
		}
		if seen != nil {
			seen[name] = struct{}{}
		}
	}
	space := p.bindings[element.Name.Space]
	if element.Name.Space != "" && space == 0 {
		return 0, compositionXMLSyntax("undeclared element prefix")
	}
	return space, nil
}

func compositionDeclaration(name xml.Name) (string, bool) {
	if name.Space == "xmlns" {
		return name.Local, true
	}
	return "", name.Space == "" && name.Local == "xmlns"
}

func (p *compositionParser) bindNamespace(prefix, uri string) error {
	if prefix == "xmlns" || uri == compositionXMLNSNamespace ||
		prefix != "" && uri == "" || (prefix == "xml") != (uri == compositionXMLNamespace) {
		return compositionXMLSyntax("invalid namespace binding")
	}
	id, known := p.names[uri]
	if !known {
		id = len(p.names)
		p.names[uri] = id
	}
	prior, had := p.bindings[prefix]
	p.changes = append(p.changes, compositionBinding{prefix, prior, had})
	p.bindings[prefix] = id
	return nil
}

func (p *compositionParser) leaveNamespace(start int) {
	for i := len(p.changes) - 1; i >= start; i-- {
		binding := p.changes[i]
		if binding.had {
			p.bindings[binding.prefix] = binding.prior
		} else {
			delete(p.bindings, binding.prefix)
		}
	}
	clear(p.changes[start:])
	p.changes = p.changes[:start]
}

func validCompositionQName(name xml.Name) bool {
	if name.Local == "" || strings.ContainsRune(name.Local, ':') {
		return false
	}
	// RawToken validates the input XML Name. In a QName the portion after
	// a colon must also start with an XML NameStartChar.
	first, width := utf8.DecodeRuneInString(name.Local)
	if first < utf8.RuneSelf {
		return first == '_' || first >= 'A' && first <= 'Z' || first >= 'a' && first <= 'z'
	}
	_, err := xmltree.NewElement([]byte(name.Local[:width]))
	return err == nil
}

func checkCompositionInstruction(target string, rawTargetLength int, raw []byte, offset int) error {
	if strings.EqualFold(target, "xml") {
		if offset != 0 || target != "xml" {
			return compositionXMLSyntax("misplaced XML declaration")
		}
		// Validate the full declaration grammar with the lexical XML parser.
		const root = "<x/>"
		if len(raw) > xmltree.MaxInputBytes-len(root) {
			return compositionXMLSyntax("XML declaration leaves no room for a root")
		}
		declaration := make([]byte, 0, len(raw)+len(root))
		declaration = append(declaration, raw...)
		_, err := xmltree.Parse(append(declaration, root...))
		return err
	}
	if len(raw) < 2+rawTargetLength {
		return compositionXMLSyntax("invalid processing instruction")
	}
	data := raw[2+rawTargetLength:]
	if strings.ContainsRune(target, ':') || !bytes.Equal(data, []byte("?>")) && (len(data) == 0 || !compositionXMLSpace(data[0])) {
		return compositionXMLSyntax("invalid processing instruction")
	}
	return nil
}

// The tokenizer checks the attribute grammar except for separating spaces.
// Validate references and normalize XML whitespace in namespace declarations.
func readCompositionAttributes(raw []byte, attributes []xml.Attr) bool {
	for i := range attributes {
		begin := bytes.IndexAny(raw, "\"'")
		if begin < 0 {
			return false
		}
		quote := raw[begin]
		value := raw[begin+1:]
		end := bytes.IndexByte(value, quote)
		if end < 0 || !validCompositionReferences(value[:end]) {
			return false
		}
		raw = value[end+1:]
		if i+1 < len(attributes) && (len(raw) == 0 || !compositionXMLSpace(raw[0])) {
			return false
		}
		if _, declared := compositionDeclaration(attributes[i].Name); declared && bytes.ContainsAny(value[:end], "\t\r\n") {
			normalized, ok := normalizedCompositionAttribute(value[:end], quote)
			if !ok {
				return false
			}
			attributes[i].Value = normalized
		}
	}
	return true
}

func normalizedCompositionAttribute(raw []byte, quote byte) (string, bool) {
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte(" "))
	field := make([]byte, 0, len(raw)+8)
	field = append(field, "<x a="...)
	field = append(field, quote)
	for _, b := range raw {
		if compositionXMLSpace(b) {
			b = ' '
		}
		field = append(field, b)
	}
	field = append(field, quote, '/', '>')
	token, err := xml.NewDecoder(bytes.NewReader(field)).RawToken()
	element, ok := token.(xml.StartElement)
	if err != nil || !ok || len(element.Attr) != 1 {
		return "", false
	}
	return element.Attr[0].Value, true
}

func compositionXMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// Go's tokenizer decodes surrogate references to U+FFFD. XML character
// references must designate a valid XML character.
func validCompositionReferences(raw []byte) bool {
	for {
		_, rest, found := bytes.Cut(raw, []byte("&#"))
		if !found {
			return true
		}
		digits, tail, found := bytes.Cut(rest, []byte(";"))
		if !found {
			return false
		}
		base := 10
		if hexadecimal, ok := bytes.CutPrefix(digits, []byte("x")); ok {
			digits, base = hexadecimal, 16
		}
		number, err := strconv.ParseUint(string(digits), base, 32)
		if err != nil || number >= 0xd800 && number <= 0xdfff {
			return false
		}
		raw = tail
	}
}

func (p *compositionParser) originalQName(name xml.Name) xml.Name {
	return xml.Name{Space: p.originalName(name.Space), Local: p.originalName(name.Local)}
}

func (p *compositionParser) originalName(alias string) string {
	if name, ok := p.originalNames[alias]; ok {
		return name
	}
	return alias
}

// The standard tokenizer uses an older XML name table. On a syntax error
// in non-ASCII input, retry with validated XML 1.0 names represented by
// ordinary ASCII aliases. The bounded input has at most one alias per byte,
// so each alias fits in five bytes. Text, quotes and separators are intact.
func adaptCompositionNames(src []byte) ([]byte, map[string]string, error) {
	a := compositionNameAdapter{
		input:     src,
		output:    make([]byte, 0, len(src)),
		aliases:   make(map[string]string),
		originals: make(map[string]string),
	}
	for len(a.input) != 0 {
		markup := bytes.IndexByte(a.input, '<')
		if markup < 0 {
			a.copy(len(a.input))
			break
		}
		a.copy(markup)
		if err := a.markup(); err != nil {
			if a.sawUnicode || errors.Is(err, xmltree.ErrLimit) {
				return nil, nil, err
			}
			return nil, nil, nil
		}
	}
	if !a.sawUnicode {
		return nil, nil, nil
	}
	return a.output, a.originals, nil
}

type compositionNameAdapter struct {
	input, output        []byte
	aliases, originals   map[string]string
	elements, attributes int
	sawUnicode           bool
}

func (a *compositionNameAdapter) markup() error {
	switch {
	case bytes.HasPrefix(a.input, []byte("<!--")):
		a.copy(4)
		return a.copyThrough("-->")
	case bytes.HasPrefix(a.input, []byte("<![CDATA[")):
		a.copy(9)
		return a.copyThrough("]]>")
	case bytes.HasPrefix(a.input, []byte("<?")):
		a.copy(2)
		if err := a.name(false); err != nil {
			return err
		}
		return a.copyThrough("?>")
	case bytes.HasPrefix(a.input, []byte("</")):
		a.copy(2)
		if err := a.name(true); err != nil {
			return err
		}
		return a.copyThrough(">")
	case bytes.HasPrefix(a.input, []byte("<!")):
		return compositionXMLSyntax("unsupported XML directive")
	default:
		a.copy(1)
		return a.startTag()
	}
}

func (a *compositionNameAdapter) startTag() error {
	a.elements++
	if a.elements > xmltree.MaxInputElements {
		return fmt.Errorf("%w: composition XML elements", xmltree.ErrLimit)
	}
	if err := a.name(true); err != nil {
		return err
	}
	for {
		separated := a.copySpace()
		switch {
		case bytes.HasPrefix(a.input, []byte(">")):
			a.copy(1)
			return nil
		case bytes.HasPrefix(a.input, []byte("/>")):
			a.copy(2)
			return nil
		case !separated:
			return compositionXMLSyntax("expected attribute separator or end of opening tag")
		}
		a.attributes++
		if a.attributes > xmltree.MaxInputAttributes {
			return fmt.Errorf("%w: composition XML attributes", xmltree.ErrLimit)
		}
		if err := a.name(true); err != nil {
			return err
		}
		a.copySpace()
		if len(a.input) == 0 || a.input[0] != '=' {
			return compositionXMLSyntax("missing attribute assignment")
		}
		a.copy(1)
		a.copySpace()
		if len(a.input) == 0 || a.input[0] != '"' && a.input[0] != '\'' {
			return compositionXMLSyntax("missing attribute quote")
		}
		quote := a.input[0]
		a.copy(1)
		if err := a.copyThrough(string(quote)); err != nil {
			return err
		}
	}
}

func (a *compositionNameAdapter) name(allowPrefix bool) error {
	end := bytes.IndexAny(a.input, " \t\r\n<>/=?\"'")
	if end < 0 {
		end = len(a.input)
	}
	raw := a.input[:end]
	a.input = a.input[end:]
	prefix, local, qualified := bytes.Cut(raw, []byte(":"))
	if qualified && !allowPrefix {
		return compositionXMLSyntax("invalid processing instruction target")
	}
	if err := a.component(prefix); err != nil {
		return err
	}
	if qualified {
		a.output = append(a.output, ':')
		return a.component(local)
	}
	return nil
}

func (a *compositionNameAdapter) component(source []byte) error {
	if bytes.ContainsRune(source, ':') {
		return compositionXMLSyntax("invalid qualified name")
	}
	original := string(source)
	switch original {
	case "xml", "xmlns":
		a.output = append(a.output, source...)
		return nil
	}
	alias, exists := a.aliases[original]
	if !exists {
		if _, err := xmltree.NewElement(source); err != nil {
			return compositionXMLSyntax("invalid XML name")
		}
		for _, b := range source {
			if b >= utf8.RuneSelf {
				a.sawUnicode = true
				break
			}
		}
		alias = "n" + strconv.FormatInt(int64(len(a.aliases)), 36)
		a.aliases[original] = alias
		a.originals[alias] = original
	}
	a.output = append(a.output, alias...)
	return nil
}

func (a *compositionNameAdapter) copy(length int) {
	a.output = append(a.output, a.input[:length]...)
	a.input = a.input[length:]
}

func (a *compositionNameAdapter) copySpace() bool {
	length := len(a.input) - len(bytes.TrimLeft(a.input, " \t\r\n"))
	a.copy(length)
	return length != 0
}

func (a *compositionNameAdapter) copyThrough(delimiter string) error {
	end := bytes.Index(a.input, []byte(delimiter))
	if end < 0 {
		return compositionXMLSyntax("unclosed markup")
	}
	a.copy(end + len(delimiter))
	return nil
}
