package xmltree

import (
	"bytes"
	"fmt"
	"unicode/utf8"
)

const (
	// MaxInputBytes is the largest counted document the parser accepts.
	MaxInputBytes = 1 << 20
	// MaxInputElements bounds the number of elements in one parsed tree.
	MaxInputElements = 16384
	// MaxInputAttributes bounds the number of attributes in one parsed tree.
	MaxInputAttributes = 32768

	maxXMLDepth = 128
)

// ParseOptions selects lexical policy for one XML input.
type ParseOptions struct {
	// CaseSensitiveEndTags requires identical opening and closing names.
	// The zero value uses the same ASCII folding as Parse.
	CaseSensitiveEndTags bool
}

// Parse parses one UTF-8 lexical XML tree from exactly input's length.
// Names, attribute values and ordinary leaf content borrow input. Parse
// does not modify input. Keep the backing bytes stable while reading the
// tree. Use Clone to obtain independent storage.
//
// A node can have ordered child elements or a single contiguous text value.
// Comments and processing instructions around the root and between children
// are omitted. End tags match using ASCII case folding. Directives and
// CDATA are outside this profile. Parsing is bounded to 1 MiB, 128 nested
// elements, 16,384 total elements and 32,768 attributes. Parse returns no
// root on error.
func Parse(input []byte) (*Element, error) {
	return ParseWithOptions(input, ParseOptions{})
}

// ParseWithOptions parses exact-length XML with the selected tag policy.
// The input lifetime and size limits are the same as for Parse.
func ParseWithOptions(input []byte, options ParseOptions) (*Element, error) {
	if len(input) > MaxInputBytes {
		return nil, fmt.Errorf("%w: XML input exceeds %d bytes", ErrLimit, MaxInputBytes)
	}
	p := xmlParser{input: input[:len(input):len(input)], caseSensitive: options.CaseSensitiveEndTags}
	p.consume("\xef\xbb\xbf")
	if err := p.skipMisc(p.offset); err != nil {
		return nil, err
	}
	root, err := p.element(1)
	if err != nil {
		return nil, err
	}
	if err := p.skipMisc(-1); err != nil {
		return nil, err
	}
	if p.offset != len(p.input) {
		return nil, p.invalid("data after the root element")
	}
	return root, nil
}

type xmlParser struct {
	input         []byte
	offset        int
	elements      int
	attributes    int
	caseSensitive bool
}

func (p *xmlParser) element(depth int) (*Element, error) {
	if depth > maxXMLDepth || p.elements == MaxInputElements {
		return nil, fmt.Errorf("%w at byte %d: XML element nesting or count", ErrLimit, p.offset)
	}
	if !p.consume("<") {
		return nil, p.invalid("expected an element")
	}
	name := p.name()
	if !validXMLName(name) {
		return nil, p.invalid("invalid opening name")
	}
	node := &Element{Name: name}
	p.elements++
	empty, err := p.attributesOf(node)
	if err != nil {
		return nil, err
	}
	if empty {
		return node, nil
	}
	var omittedMarkup bool
	for p.offset < len(p.input) {
		switch {
		case p.consume("</"):
			end := p.name()
			p.skipSpace()
			equal := bytes.Equal(name, end)
			if !p.caseSensitive && !equal {
				equal = equalASCII(name, end)
			}
			if !equal || !p.consume(">") {
				return nil, p.invalid("invalid or unmatched closing tag")
			}
			return node, nil
		case p.has("<!--") || p.has("<?"):
			if len(node.Content) != 0 {
				return nil, p.invalid("markup inside a text leaf")
			}
			if err := p.skipMisc(-1); err != nil {
				return nil, err
			}
			omittedMarkup = true
		case p.has("<!"):
			return nil, p.invalid("unsupported XML declaration or CDATA")
		case p.has("<"):
			if len(node.Content) != 0 {
				return nil, p.invalid("text beside child elements")
			}
			child, err := p.element(depth + 1)
			if err != nil {
				return nil, err
			}
			child.parent = node
			node.children = append(node.children, child)
		default:
			start := p.offset
			length := bytes.IndexByte(p.input[start:], '<')
			if length < 0 {
				return nil, p.invalid("missing closing tag")
			}
			p.offset += length
			raw := p.span(start, p.offset)
			if !validXMLLexical(raw, 0) {
				return nil, p.invalid("invalid text")
			}
			trimmed := bytes.TrimLeft(raw, " \t\r\n")
			if len(trimmed) == 0 {
				continue
			}
			if len(node.children) != 0 || omittedMarkup {
				return nil, p.invalid("text beside child markup")
			}
			node.Content = trimmed
		}
	}
	return nil, p.invalid("missing closing tag")
}

func (p *xmlParser) attributesOf(node *Element) (empty bool, err error) {
	var seen map[string]struct{}
	for {
		separated := p.skipSpace()
		switch {
		case p.consume("/>"):
			return true, nil
		case p.consume(">"):
			return false, nil
		case !separated:
			return false, p.invalid("expected whitespace before an attribute or the end of the tag")
		case p.attributes == MaxInputAttributes:
			return false, fmt.Errorf("%w at byte %d: XML attribute count", ErrLimit, p.offset)
		}
		name, value, err := p.attribute()
		if err != nil {
			return false, err
		}
		if seen == nil {
			seen = make(map[string]struct{})
		}
		if _, duplicate := seen[string(name)]; duplicate {
			return false, p.invalid("duplicate attribute name")
		}
		seen[string(name)] = struct{}{}
		node.attributes = append(node.attributes, &Attribute{Name: name, Value: value, owner: node})
		p.attributes++
	}
}

func (p *xmlParser) attribute() (name, value []byte, err error) {
	name = p.name()
	if !validXMLName(name) {
		return nil, nil, p.invalid("invalid attribute name")
	}
	p.skipSpace()
	if !p.consume("=") {
		return nil, nil, p.invalid("expected attribute assignment")
	}
	p.skipSpace()
	if p.offset == len(p.input) {
		return nil, nil, p.invalid("missing quoted attribute value")
	}
	quote := p.input[p.offset]
	if quote != '\'' && quote != '"' {
		return nil, nil, p.invalid("expected a quoted attribute")
	}
	p.offset++
	length := bytes.IndexByte(p.input[p.offset:], quote)
	if length < 0 {
		return nil, nil, p.invalid("unclosed attribute value")
	}
	value = p.span(p.offset, p.offset+length)
	p.offset += length + 1
	if !validXMLLexical(value, quote) {
		return nil, nil, p.invalid("invalid attribute value")
	}
	return name, value, nil
}

func (p *xmlParser) skipMisc(declarationOffset int) error {
	for {
		p.skipSpace()
		start := p.offset
		switch {
		case p.consume("<!--"):
			length := bytes.Index(p.input[p.offset:], []byte("-->"))
			if length < 0 {
				return p.invalid("unclosed comment")
			}
			raw := p.input[p.offset : p.offset+length]
			if bytes.Contains(raw, []byte("--")) || bytes.HasSuffix(raw, []byte("-")) || !validXMLCharacters(raw) {
				return p.invalid("invalid comment")
			}
			p.offset += length + 3
		case p.consume("<?"):
			if err := p.instruction(start == declarationOffset); err != nil {
				return err
			}
		default:
			return nil
		}
	}
}

func (p *xmlParser) instruction(allowDeclaration bool) error {
	target := p.name()
	if !validXMLName(target) {
		return p.invalid("invalid processing instruction target")
	}
	if equalASCII(target, []byte("xml")) {
		if !allowDeclaration || !bytes.Equal(target, []byte("xml")) {
			return p.invalid("misplaced XML declaration")
		}
		return p.declaration()
	}
	if p.consume("?>") {
		return nil
	}
	if !p.skipSpace() {
		return p.invalid("expected whitespace after processing instruction target")
	}
	length := bytes.Index(p.input[p.offset:], []byte("?>"))
	if length < 0 || !validXMLCharacters(p.input[p.offset:p.offset+length]) {
		return p.invalid("invalid processing instruction")
	}
	p.offset += length + 2
	return nil
}

func (p *xmlParser) declaration() error {
	if !p.skipSpace() {
		return p.invalid("expected XML declaration version")
	}
	name, value, err := p.attribute()
	if err != nil || !bytes.Equal(name, []byte("version")) || !bytes.Equal(value, []byte("1.0")) {
		return p.invalid("expected XML declaration version 1.0")
	}
	separated := p.skipSpace()
	if p.consume("?>") {
		return nil
	}
	if !separated {
		return p.invalid("expected whitespace in XML declaration")
	}
	name, value, err = p.attribute()
	if err != nil {
		return err
	}
	if bytes.Equal(name, []byte("encoding")) {
		if !equalASCII(value, []byte("UTF-8")) {
			return p.invalid("only UTF-8 XML is supported")
		}
		separated := p.skipSpace()
		if p.consume("?>") {
			return nil
		}
		if !separated {
			return p.invalid("expected whitespace in XML declaration")
		}
		name, value, err = p.attribute()
		if err != nil {
			return err
		}
	}
	p.skipSpace()
	if !bytes.Equal(name, []byte("standalone")) ||
		(!bytes.Equal(value, []byte("yes")) && !bytes.Equal(value, []byte("no"))) ||
		!p.consume("?>") {
		return p.invalid("invalid XML declaration")
	}
	return nil
}

func (p *xmlParser) name() []byte {
	start := p.offset
	length := bytes.IndexAny(p.input[start:], " \t\r\n<>/=?")
	if length < 0 {
		length = len(p.input) - start
	}
	p.offset += length
	return p.span(start, p.offset)
}

func (p *xmlParser) skipSpace() bool {
	start := p.offset
	p.offset = len(p.input) - len(bytes.TrimLeft(p.input[start:], " \t\r\n"))
	return p.offset != start
}

func (p *xmlParser) span(start, end int) []byte {
	return p.input[start:end:end]
}

func (p *xmlParser) has(literal string) bool {
	return bytes.HasPrefix(p.input[p.offset:], []byte(literal))
}

func (p *xmlParser) consume(literal string) bool {
	if !p.has(literal) {
		return false
	}
	p.offset += len(literal)
	return true
}

func (p *xmlParser) invalid(reason string) error {
	return fmt.Errorf("%w at byte %d: %s", ErrInvalidXML, p.offset, reason)
}

func validXMLCharacters(raw []byte) bool {
	for len(raw) != 0 {
		r, n := utf8.DecodeRune(raw)
		if r == utf8.RuneError && n == 1 || !validXMLChar(r) {
			return false
		}
		raw = raw[n:]
	}
	return true
}
