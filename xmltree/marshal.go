package xmltree

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"unicode/utf8"
)

// MarshalTo writes the element and its ordered subtree to dst. If requested,
// the output starts with an XML 1.0 UTF-8 declaration. The returned count
// includes the declaration. No terminator is appended.
//
// A subtree deeper than 128 elements returns ErrLimit.
//
// Names, content and attribute values are lexical XML bytes. The destination
// must not overlap those bytes. Keep the tree stable during the call. On error
// the count is zero and dst may contain partial output. A short destination
// returns io.ErrShortBuffer.
func (e *Element) MarshalTo(dst []byte, declaration bool) (int, error) {
	writer := lexicalXMLWriter{remaining: dst}
	e.writeXML(&writer, declaration)
	if writer.err != nil {
		return 0, writer.err
	}
	return len(dst) - len(writer.remaining), nil
}

// EncodedSize returns the exact byte count MarshalTo needs for the same
// declaration setting. It validates the tree without writing output.
func (e *Element) EncodedSize(declaration bool) (int, error) {
	writer := lexicalXMLWriter{countOnly: true}
	e.writeXML(&writer, declaration)
	if writer.err != nil {
		return 0, writer.err
	}
	return writer.count, nil
}

func (e *Element) writeXML(writer *lexicalXMLWriter, declaration bool) {
	if declaration {
		writer.write([]byte(xml.Header))
	}
	writer.element(e, 1)
}

type lexicalXMLWriter struct {
	remaining []byte
	err       error
	countOnly bool
	count     int
}

func (w *lexicalXMLWriter) write(value []byte) {
	if w.err != nil {
		return
	}
	if w.countOnly {
		if len(value) > math.MaxInt-w.count {
			w.err = ErrLimit
			return
		}
		w.count += len(value)
		return
	}
	if len(value) > len(w.remaining) {
		w.err = io.ErrShortBuffer
		return
	}
	w.remaining = w.remaining[copy(w.remaining, value):]
}

func (w *lexicalXMLWriter) element(element *Element, depth int) {
	if w.err != nil {
		return
	}
	if depth > maxXMLDepth {
		w.err = fmt.Errorf("%w: XML element depth exceeds %d", ErrLimit, maxXMLDepth)
		return
	}
	if element == nil || !validXMLName(element.Name) {
		w.err = fmt.Errorf("%w: invalid element name", ErrInvalidXML)
		return
	}
	if len(element.children) > 0 && len(element.Content) > 0 || !validXMLLexical(element.Content, 0) {
		w.err = fmt.Errorf("%w: invalid element content", ErrInvalidXML)
		return
	}

	w.write([]byte("<"))
	w.write(element.Name)
	if w.err != nil {
		return
	}
	var attributeNames map[string]struct{}
	if len(element.attributes) > 1 {
		attributeNames = make(map[string]struct{})
	}
	for _, attribute := range element.attributes {
		w.attribute(element, attribute, attributeNames)
		if w.err != nil {
			return
		}
	}
	if len(element.children) == 0 && len(element.Content) == 0 {
		w.write([]byte("/>"))
		return
	}
	w.write([]byte(">"))
	w.write(element.Content)
	for _, child := range element.children {
		if w.err != nil {
			return
		}
		if child == nil || child.parent != element {
			w.err = fmt.Errorf("%w: invalid child ownership", ErrInvalidXML)
			return
		}
		w.element(child, depth+1)
	}
	w.write([]byte("</"))
	w.write(element.Name)
	w.write([]byte(">"))
}

func (w *lexicalXMLWriter) attribute(element *Element, attribute *Attribute, names map[string]struct{}) {
	if attribute == nil || attribute.owner != element || !validXMLName(attribute.Name) {
		w.err = fmt.Errorf("%w: invalid attribute", ErrInvalidXML)
		return
	}
	if names != nil {
		name := string(attribute.Name)
		if _, exists := names[name]; exists {
			w.err = fmt.Errorf("%w: duplicate attribute", ErrInvalidXML)
			return
		}
		names[name] = struct{}{}
	}
	quote := byte('"')
	if bytes.IndexByte(attribute.Value, quote) >= 0 {
		quote = '\''
	}
	if !validXMLLexical(attribute.Value, quote) {
		w.err = fmt.Errorf("%w: invalid attribute value", ErrInvalidXML)
		return
	}
	w.write([]byte(" "))
	w.write(attribute.Name)
	w.write([]byte{'=', quote})
	w.write(attribute.Value)
	w.write([]byte{quote})
}

func validXMLName(name []byte) bool {
	if len(name) == 0 {
		return false
	}
	first, width := utf8.DecodeRune(name)
	if first == utf8.RuneError && width == 1 || !xmlNameStart(first) {
		return false
	}
	for name = name[width:]; len(name) != 0; name = name[width:] {
		var r rune
		r, width = utf8.DecodeRune(name)
		if r == utf8.RuneError && width == 1 || !xmlNameChar(r) {
			return false
		}
	}
	return true
}

// The additional XML 1.0 Fifth Edition ranges include names that older
// XML tokenizers do not recognize.
func xmlNameStart(r rune) bool {
	return r == ':' || r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' ||
		r >= 0xC0 && r <= 0xD6 || r >= 0xD8 && r <= 0xF6 ||
		r >= 0xF8 && r <= 0x2FF || r >= 0x370 && r <= 0x37D ||
		r >= 0x37F && r <= 0x1FFF || r >= 0x200C && r <= 0x200D ||
		r >= 0x2070 && r <= 0x218F || r >= 0x2C00 && r <= 0x2FEF ||
		r >= 0x3001 && r <= 0xD7FF || r >= 0xF900 && r <= 0xFDCF ||
		r >= 0xFDF0 && r <= 0xFFFD || r >= 0x10000 && r <= 0xEFFFF
}

func xmlNameChar(r rune) bool {
	return xmlNameStart(r) || r == '-' || r == '.' || r >= '0' && r <= '9' ||
		r == 0xB7 || r >= 0x300 && r <= 0x36F || r >= 0x203F && r <= 0x2040
}

func validXMLChar(r rune) bool {
	return r == '\t' || r == '\n' || r == '\r' || r >= 0x20 && r <= 0xD7FF ||
		r >= 0xE000 && r <= 0xFFFD || r >= 0x10000 && r <= utf8.MaxRune
}

// quote is zero for character data, or the delimiter around an attribute value.
func validXMLLexical(value []byte, quote byte) bool {
	if quote == 0 && bytes.Contains(value, []byte("]]>")) {
		return false
	}
	for len(value) != 0 {
		switch value[0] {
		case '<', quote:
			return false
		case '&':
			reference, remainder, found := bytes.Cut(value[1:], []byte(";"))
			if !found || !validXMLReference(reference) {
				return false
			}
			value = remainder
		default:
			r, width := utf8.DecodeRune(value)
			if r == utf8.RuneError && width == 1 || !validXMLChar(r) {
				return false
			}
			value = value[width:]
		}
	}
	return true
}

func validXMLReference(reference []byte) bool {
	switch string(reference) {
	case "amp", "lt", "gt", "apos", "quot":
		return true
	}
	if len(reference) == 0 || reference[0] != '#' {
		return false
	}
	digits := reference[1:]
	var base rune = 10
	if len(digits) > 0 && digits[0] == 'x' {
		base, digits = 16, digits[1:]
	}
	if len(digits) == 0 {
		return false
	}
	var value rune
	for _, digit := range digits {
		var d rune
		switch {
		case digit >= '0' && digit <= '9':
			d = rune(digit - '0')
		case digit >= 'A' && digit <= 'F':
			d = rune(digit-'A') + 10
		case digit >= 'a' && digit <= 'f':
			d = rune(digit-'a') + 10
		default:
			return false
		}
		if d >= base || value > (utf8.MaxRune-d)/base {
			return false
		}
		value = value*base + d
	}
	return validXMLChar(value)
}
