package message

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/sipforge/sipforge-go/xmltree"
)

// ParseComposition reads one counted UTF-8 XML 1.0 indication. The parsed
// values remain valid after src is reused. Malformed XML and resource limits
// identify the corresponding xmltree error. Invalid indication content
// returns ErrInvalidComposition.
func ParseComposition(src []byte) (Composition, error) {
	if len(src) > xmltree.MaxInputBytes {
		return Composition{}, fmt.Errorf("%w: composition XML input bytes", xmltree.ErrLimit)
	}
	if !validCompositionText(string(src)) {
		return Composition{}, compositionXMLSyntax("invalid UTF-8 or XML character")
	}
	src = bytes.TrimPrefix(src, []byte{0xef, 0xbb, 0xbf})
	value, err := parseCompositionTokens(src, nil)
	if !compositionNeedsNameAdapter(src, err) {
		return value, err
	}
	adapted, names, adaptErr := adaptCompositionNames(src)
	if adaptErr != nil {
		return Composition{}, adaptErr
	}
	if adapted == nil {
		return value, err
	}
	return parseCompositionTokens(adapted, names)
}

func compositionNeedsNameAdapter(src []byte, err error) bool {
	var syntax *xml.SyntaxError
	if !errors.As(err, &syntax) {
		return false
	}
	for _, b := range src {
		if b >= 0x80 {
			return true
		}
	}
	return false
}

func parseCompositionTokens(src []byte, originalNames map[string]string) (Composition, error) {
	decoder := xml.NewDecoder(bytes.NewReader(src))
	parser := compositionParser{
		names: map[string]int{
			"": 0, CompositionNamespace: compositionNamespaceID, compositionXMLNamespace: xmlNamespaceID,
		},
		bindings:      map[string]int{"xml": xmlNamespaceID},
		originalNames: originalNames,
	}
	for {
		start := int(decoder.InputOffset())
		token, err := decoder.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Composition{}, fmt.Errorf("%w: %w", xmltree.ErrInvalidXML, err)
		}
		raw := src[start:int(decoder.InputOffset())]
		if err := parser.read(token, raw, start); err != nil {
			return Composition{}, err
		}
	}
	if !parser.rootSeen || len(parser.elements) != 0 {
		return Composition{}, compositionXMLSyntax("missing or unclosed root")
	}
	if parser.semanticErr != nil {
		return Composition{}, parser.semanticErr
	}
	if parser.last == 0 {
		return Composition{}, fmt.Errorf("%w: missing state", ErrInvalidComposition)
	}
	return parser.value, nil
}

const (
	compositionNamespaceID = 1
	xmlNamespaceID         = 2
	compositionXMLDepth    = 128
)

type compositionField uint8

const (
	compositionState compositionField = iota + 1
	compositionLastActive
	compositionMediaHint
	compositionRefresh
)

type compositionParser struct {
	originalNames                map[string]string
	names                        map[string]int
	bindings                     map[string]int
	changes                      []compositionBinding
	elements                     []compositionElement
	elementCount, attributeCount int
	rootSeen                     bool

	value       Composition
	semanticErr error
	last, field compositionField
	extensions  bool
	text        strings.Builder
}

type compositionElement struct {
	name       xml.Name
	scopeStart int
}

type compositionBinding struct {
	prefix string
	prior  int
	had    bool
}

func (p *compositionParser) read(token xml.Token, raw []byte, offset int) error {
	switch token := token.(type) {
	case xml.StartElement:
		if p.originalNames != nil {
			token.Name = p.originalQName(token.Name)
			for i := range token.Attr {
				token.Attr[i].Name = p.originalQName(token.Attr[i].Name)
			}
		}
		return p.start(token, raw)
	case xml.EndElement:
		if p.originalNames != nil {
			token.Name = p.originalQName(token.Name)
		}
		return p.end(token)
	case xml.CharData:
		depth := len(p.elements)
		if depth == 0 {
			if len(bytes.Trim(raw, " \t\r\n")) != 0 {
				return compositionXMLSyntax("nonwhitespace outside root")
			}
			return nil
		}
		if !bytes.HasPrefix(raw, []byte("<![CDATA[")) && !validCompositionReferences(raw) {
			return compositionXMLSyntax("invalid character reference")
		}
		if p.semanticErr == nil {
			if depth == 1 && len(bytes.Trim(token, " \t\r\n")) != 0 {
				p.invalid("text beside composition fields")
			} else if depth == 2 && p.field != 0 {
				p.text.Write(token)
			}
		}
	case xml.ProcInst:
		return checkCompositionInstruction(p.originalName(token.Target), len(token.Target), raw, offset)
	case xml.Directive:
		return compositionXMLSyntax("unsupported XML directive")
	}
	return nil
}

func (p *compositionParser) start(element xml.StartElement, raw []byte) error {
	depth := len(p.elements) + 1
	p.elementCount++
	p.attributeCount += len(element.Attr)
	if depth > compositionXMLDepth || p.elementCount > xmltree.MaxInputElements || p.attributeCount > xmltree.MaxInputAttributes {
		return fmt.Errorf("%w: composition XML elements, nesting or attributes", xmltree.ErrLimit)
	}
	if depth == 1 && p.rootSeen {
		return compositionXMLSyntax("multiple roots")
	}
	if !readCompositionAttributes(raw, element.Attr) {
		return compositionXMLSyntax("malformed XML attributes")
	}
	start := len(p.changes)
	space, err := p.startNamespace(element)
	if err != nil {
		return err
	}
	p.elements = append(p.elements, compositionElement{name: element.Name, scopeStart: start})
	p.rootSeen = true
	if p.semanticErr != nil {
		return nil
	}
	switch depth {
	case 1:
		if space != compositionNamespaceID || element.Name.Local != "isComposing" {
			p.invalid("unexpected root")
		}
	case 2:
		p.startField(space, element.Name.Local)
	case 3:
		if p.field != 0 {
			p.invalid("child markup in a composition field")
		}
	}
	return nil
}

func (p *compositionParser) end(element xml.EndElement) error {
	depth := len(p.elements)
	if depth == 0 || p.elements[depth-1].name != element.Name {
		return compositionXMLSyntax("mismatched closing name")
	}
	p.leaveNamespace(p.elements[depth-1].scopeStart)
	p.elements = p.elements[:depth-1]
	if depth == 2 && p.semanticErr == nil && p.field != 0 {
		p.finishField()
	}
	return nil
}

func (p *compositionParser) startField(space int, local string) {
	if space != compositionNamespaceID {
		if space == 0 || p.last == 0 {
			p.invalid("unexpected extension element")
		}
		p.extensions = true
		return
	}
	var field compositionField
	switch local {
	case "state":
		field = compositionState
	case "lastactive":
		field = compositionLastActive
	case "contenttype":
		field = compositionMediaHint
	case "refresh":
		field = compositionRefresh
	}
	if p.extensions || field <= p.last || p.last == 0 && field != compositionState {
		p.invalid("unexpected or repeated composition field")
		return
	}
	p.last, p.field = field, field
}

func (p *compositionParser) finishField() {
	value := p.text.String()
	switch p.field {
	case compositionState:
		p.value.Active = value == "active"
	case compositionLastActive:
		value = trimCompositionSpace(value)
		if !validCompositionDateTime(value) {
			p.invalid("invalid lastactive")
		} else {
			p.value.LastActive = value
		}
	case compositionMediaHint:
		p.value.MediaHint, p.value.HasMediaHint = value, true
	case compositionRefresh:
		value = trimCompositionSpace(value)
		if !validCompositionRefresh(value) {
			p.invalid("invalid refresh")
		} else {
			p.value.Refresh = value
		}
	}
	p.text.Reset()
	p.field = 0
}

func (p *compositionParser) invalid(reason string) {
	p.semanticErr = fmt.Errorf("%w: %s", ErrInvalidComposition, reason)
}

func compositionXMLSyntax(reason string) error {
	return fmt.Errorf("%w: %s", xmltree.ErrInvalidXML, reason)
}
