package xmltree_test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/xmltree"
)

func newElement(t *testing.T, name string) *xmltree.Element {
	t.Helper()
	element, err := xmltree.NewElement([]byte(name))
	if err != nil || element == nil {
		t.Fatalf("NewElement(%q) = %v, %v", name, element, err)
	}
	return element
}

func newAttribute(t *testing.T, name, value string) *xmltree.Attribute {
	t.Helper()
	attr, err := xmltree.NewAttribute([]byte(name), []byte(value))
	if err != nil || attr == nil {
		t.Fatalf("NewAttribute(%q, %q) = %v, %v", name, value, attr, err)
	}
	return attr
}

func TestXMLTreeConstructionCopiesFieldsAndAppendsInOrder(t *testing.T) {
	name, attrName, value := []byte("parent"), []byte("z"), []byte(" value ")
	root, err := xmltree.NewElement(name)
	if err != nil || root == nil {
		t.Fatalf("NewElement = %v, %v", root, err)
	}
	attr, err := xmltree.NewAttribute(attrName, value)
	if err != nil || attr == nil {
		t.Fatalf("NewAttribute = %v, %v", attr, err)
	}
	if len(root.Content) != 0 || len(root.Children()) != 0 || len(root.Attributes()) != 0 {
		t.Fatalf("new element unexpectedly populated: %+v", root)
	}
	clear(name)
	clear(attrName)
	clear(value)
	if string(root.Name) != "parent" || string(attr.Name) != "z" || string(attr.Value) != " value " {
		t.Fatalf("constructed fields borrow input: %q, %q, %q", root.Name, attr.Name, attr.Value)
	}
	for _, child := range []*xmltree.Element{newElement(t, "B"), newElement(t, "A")} {
		if err := root.AppendChild(child); err != nil {
			t.Fatal(err)
		}
	}
	for _, attribute := range []*xmltree.Attribute{attr, newAttribute(t, "x", "")} {
		if err := root.AppendAttribute(attribute); err != nil {
			t.Fatal(err)
		}
	}
	if got := elementNames(root.Children()); !slices.Equal(got, []string{"B", "A"}) {
		t.Fatalf("child append order = %q", got)
	}
	if got := attributeValues(root.Attributes()); !slices.Equal(got, []string{"z= value ", "x="}) {
		t.Fatalf("attribute order or empty value = %q", got)
	}
}

func TestXMLTreeCloneOwnsOnlySelectedSubtree(t *testing.T) {
	backing := []byte("<P><S z=\"v\" a=\"w\"><C>text</C><D/></S><T/></P>")
	root := parseElement(t, backing)
	selected := root.Children()[0]
	clone := selected.Clone()
	if clone == nil || clone == selected || clone.Children()[0] == selected.Children()[0] ||
		clone.Attributes()[0] == selected.Attributes()[0] {
		t.Fatal("clone shares mutable node records")
	}
	ca := clone.Attributes()[0]
	clone.Name[0], ca.Name[0], ca.Value[0], clone.Children()[0].Content[0] = 'Q', 'n', 'x', 'b'
	sa := selected.Attributes()[0]
	if string(selected.Name) != "S" || string(sa.Name) != "z" || string(sa.Value) != "v" || string(selected.Children()[0].Content) != "text" {
		t.Fatal("editing the clone changed the source branch")
	}
	clear(backing)
	if string(clone.Name) != "Q" || !slices.Equal(attributeValues(clone.Attributes()), []string{"n=x", "a=w"}) ||
		!slices.Equal(elementNames(clone.Children()), []string{"C", "D"}) || string(clone.Children()[0].Content) != "bext" {
		t.Fatalf("clone lost data or copied outside the selected branch: root %q attributes %q children %q leaf %q",
			clone.Name, attributeValues(clone.Attributes()), elementNames(clone.Children()), clone.Children()[0].Content)
	}
}

func TestXMLTreeOrderedASCIILookup(t *testing.T) {
	root := parseElement(t, []byte(`<Root Mode="ON" mode=""><Group><TAG/></Group><tag id="direct"/><Tail/><Tag id="later"/><K/></Root>`))
	children := root.Children()
	if got := root.FindChild([]byte("TaG"), nil); got != children[1] || string(got.Name) != "tag" {
		t.Fatalf("direct lookup = %+v, want the first direct match", got)
	}
	if got := children[0].FindChild([]byte("absent"), nil); got != nil {
		t.Fatalf("absent name found %+v", got)
	}
	if got := root.FindChild([]byte("k"), nil); got != nil {
		t.Fatalf("ASCII-only lookup folded Unicode Kelvin sign: %+v", got)
	}
	if got := root.NextSibling(children[1], []byte("TaG")); got != children[3] || string(got.Name) != "Tag" {
		t.Fatalf("next sibling = %+v, want later matching child", got)
	}
	if got := root.NextSibling(children[3], []byte("Tag")); got != nil {
		t.Fatalf("next sibling wrapped around: %+v", got)
	}
	attrs := root.Attributes()
	for _, tc := range []struct {
		name  string
		value []byte
		want  *xmltree.Attribute
	}{
		{name: "any value", value: nil, want: attrs[0]},
		{name: "ASCII value fold", value: []byte("on"), want: attrs[0]},
		{name: "explicit empty", value: []byte{}, want: attrs[1]},
		{name: "unmatched value", value: []byte("off")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := root.FindAttribute([]byte("mOdE"), tc.value); got != tc.want {
				t.Fatalf("attribute lookup = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestXMLTreeDirectPredicateUsesCallerContextAndSiblingOrder(t *testing.T) {
	root := parseElement(t, []byte(`<Root><Group><Tag id="nested"/></Group><Tag id="first"/><tAG id="last"/></Root>`))
	context := struct {
		wanted  string
		visited []string
	}{wanted: "last"}
	got := root.FindChild([]byte("TaG"), func(child *xmltree.Element) bool {
		id := string(child.FindAttribute([]byte("ID"), nil).Value)
		context.visited = append(context.visited, id)
		return id == context.wanted
	})
	if got != root.Children()[2] || !slices.Equal(context.visited, []string{"first", "last"}) {
		t.Fatalf("predicate got %+v and visited %q", got, context.visited)
	}
	context.visited = nil
	if got := root.FindChild(nil, func(child *xmltree.Element) bool {
		context.visited = append(context.visited, string(child.Name))
		return false
	}); got != nil || !slices.Equal(context.visited, []string{"Group", "Tag", "tAG"}) {
		t.Fatalf("predicate without name got %+v and visited %q", got, context.visited)
	}
}

func TestXMLTreeMarshalPreservesOrderReferencesAndOutputCount(t *testing.T) {
	root := newElement(t, "R")
	for _, attr := range []*xmltree.Attribute{
		newAttribute(t, "z", "café &amp;&#x41;"), newAttribute(t, "a", "two"),
	} {
		if err := root.AppendAttribute(attr); err != nil {
			t.Fatal(err)
		}
	}
	second, first := newElement(t, "B"), newElement(t, "A")
	first.Content = []byte("naïve &lt;&#65;")
	for _, child := range []*xmltree.Element{second, first} {
		if err := root.AppendChild(child); err != nil {
			t.Fatal(err)
		}
	}
	for _, declaration := range []bool{false, true} {
		t.Run(fmt.Sprintf("declaration=%v", declaration), func(t *testing.T) {
			const guard = 0xff
			backing := bytes.Repeat([]byte{guard}, 513)
			n, err := root.MarshalTo(backing[:512], declaration)
			if err != nil || n <= 0 || n >= 512 {
				t.Fatalf("MarshalTo = %d, %v", n, err)
			}
			if !bytes.Equal(backing[n:], bytes.Repeat([]byte{guard}, len(backing)-n)) {
				t.Fatal("marshal wrote a terminator or disturbed unused destination bytes")
			}
			wire := backing[:n:n]
			if !bytes.Contains(wire, []byte("café &amp;&#x41;")) || !bytes.Contains(wire, first.Content) {
				t.Fatalf("serialized XML lost raw lexical bytes: %q", wire)
			}
			if declaration != bytes.HasPrefix(wire, []byte("<?xml ")) {
				t.Fatalf("declaration requested %v, got %q", declaration, wire)
			}
			if declaration {
				token, err := xml.NewDecoder(bytes.NewReader(wire)).RawToken()
				instruction, ok := token.(xml.ProcInst)
				fields := strings.ToLower(string(instruction.Inst))
				if err != nil || !ok || instruction.Target != "xml" ||
					(!strings.Contains(fields, `version="1.0"`) && !strings.Contains(fields, "version='1.0'")) ||
					(!strings.Contains(fields, `encoding="utf-8"`) && !strings.Contains(fields, "encoding='utf-8'")) {
					t.Fatalf("unexpected XML declaration: %v, %v", token, err)
				}
			}
			if rootCopy := parseElement(t, wire); string(rootCopy.Name) != "R" ||
				!slices.Equal(attributeValues(rootCopy.Attributes()), []string{"z=café &amp;&#x41;", "a=two"}) ||
				!slices.Equal(elementNames(rootCopy.Children()), []string{"B", "A"}) ||
				!bytes.Equal(rootCopy.Children()[1].Content, first.Content) {
				t.Fatalf("serialized order, spelling or counts changed: %q", wire)
			}
			exact := make([]byte, n)
			if size, err := root.MarshalTo(exact, declaration); err != nil || size != n || !bytes.Equal(exact, wire) {
				t.Fatalf("exact-sized repeat output = %q, %d, %v", exact, size, err)
			}
		})
	}
}

func TestXMLTreeMarshalDoesNotWritePastSuppliedLength(t *testing.T) {
	root := newElement(t, "Root")
	for _, tc := range []struct {
		description string
		length      int
		declaration bool
	}{
		{description: "empty", length: 0},
		{description: "one byte", length: 1},
		{description: "declaration does not fit", length: 1, declaration: true},
	} {
		t.Run(tc.description, func(t *testing.T) {
			const guard = 0x7d
			backing := bytes.Repeat([]byte{guard}, 16)
			n, err := root.MarshalTo(backing[:tc.length], tc.declaration)
			if err == nil || n < 0 || n > tc.length {
				t.Fatalf("short destination produced count %d and error %v", n, err)
			}
			if !bytes.Equal(backing[tc.length:], bytes.Repeat([]byte{guard}, len(backing)-tc.length)) {
				t.Fatalf("marshal wrote past supplied length despite spare capacity: %v", backing)
			}
		})
	}
}

func TestXMLTreeMarshalXMLFifthEditionName(t *testing.T) {
	// U+037F is an XML 1.0 Fifth Edition NameStartChar.
	const name = "\u037fRecord"
	root := parseElement(t, []byte("<"+name+"/>"))
	if string(root.Name) != name {
		t.Fatalf("modern XML name was rewritten during parse: %q", root.Name)
	}
	buffer := make([]byte, 128)
	n, err := root.MarshalTo(buffer, false)
	if err != nil || !bytes.HasPrefix(buffer[:n], []byte("<"+name)) {
		t.Fatalf("modern XML name was rejected or rewritten: %q, %v", buffer[:n], err)
	}
}

func TestXMLTreeMarshalRejectsMalformedLexicalData(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content []byte
	}{
		{name: "unescaped less-than", content: []byte("a < b")},
		{name: "unterminated reference", content: []byte("&amp")},
		{name: "invalid numeric reference", content: []byte("&#xD800;")},
		{name: "unsupported named entity", content: []byte("&unknown;")},
		{name: "forbidden XML character", content: []byte{0}},
		{name: "forbidden character data sequence", content: []byte("]]>")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newElement(t, "R")
			root.Content = tc.content
			if _, err := root.MarshalTo(make([]byte, 128), false); err == nil {
				t.Fatalf("serialized malformed content %q", tc.content)
			}
		})
	}
	root := newElement(t, "R")
	attr := newAttribute(t, "attr", "valid")
	if err := root.AppendAttribute(attr); err != nil {
		t.Fatal(err)
	}
	attr.Name = []byte("invalid name")
	if _, err := root.MarshalTo(make([]byte, 128), false); err == nil {
		t.Fatal("serialized an invalid edited attribute name")
	}
	attr.Name = []byte("valid")
	attr.Value = []byte("value with & undefined")
	if _, err := root.MarshalTo(make([]byte, 128), false); err == nil {
		t.Fatal("serialized a malformed edited attribute value")
	}
}

func TestXMLTreeRoundTripAttributeCanUseEitherQuoteDelimiter(t *testing.T) {
	root := parseElement(t, []byte(`<R a='"' b="'"/>`))
	buffer := make([]byte, 128)
	n, err := root.MarshalTo(buffer, false)
	if err != nil {
		t.Fatal(err)
	}
	decode := xml.NewDecoder(bytes.NewReader(buffer[:n]))
	token, err := decode.Token()
	start, ok := token.(xml.StartElement)
	if err != nil || !ok || len(start.Attr) != 2 || start.Attr[0].Value != `"` || start.Attr[1].Value != "'" {
		t.Fatalf("output did not preserve valid quoted attributes: %q, %v, %v", buffer[:n], token, err)
	}
	if _, err := decode.Token(); err != nil {
		t.Fatalf("missing valid end of root: %v", err)
	}
	if _, err := decode.Token(); !errors.Is(err, io.EOF) {
		t.Fatalf("unexpected suffix after serialized root: %v", err)
	}
}
