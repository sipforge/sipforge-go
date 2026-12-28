package xmltree_test

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/xmltree"
)

func parseElement(t *testing.T, data []byte) *xmltree.Element {
	t.Helper()
	root, err := xmltree.Parse(data)
	if err != nil || root == nil {
		t.Fatalf("Parse(%q) = %v, %v", data, root, err)
	}
	return root
}

func TestXMLTreeCountedReadOnlyInput(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		length      int
		clip        bool
	}{
		{name: "exact allocation", input: "<R/>", length: 4, clip: true},
		{name: "zero and another root out of extent", input: "<R/>\x00<S/>", length: 4},
		{name: "nonzero guard followed by another root", input: "<R/>~<S/>", length: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := []byte(tc.input)
			view := storage[:tc.length]
			if tc.clip {
				view = slices.Clip(view)
			}
			root := parseElement(t, view)
			if string(root.Name) != "R" || len(root.Content) != 0 || len(root.Attributes()) != 0 || len(root.Children()) != 0 {
				t.Fatalf("counted input produced %+v", root)
			}
			if !bytes.Equal(storage, []byte(tc.input)) {
				t.Fatalf("parse modified storage inside or outside extent: %q", storage)
			}
		})
	}
	backing := []byte("<R>\x00</R>")
	if root, err := xmltree.Parse(backing[:3]); err == nil || root != nil {
		t.Fatalf("out-of-extent closing delimiter produced root %v, error %v", root, err)
	}
}

func TestXMLTreeOrderedLexicalMarkup(t *testing.T) {
	storage := []byte("<?xml version='1.0' encoding='UTF-8'?><!--leading--><?p lead?>" +
		"<X:R xmlns:X='urn:x' X:Mode=\"on\">\r\n  <C/><?p between?><C></C>\t<!-- gap --><D/>\n</X:R>")
	root := parseElement(t, storage)
	if string(root.Name) != "X:R" || len(root.Content) != 0 {
		t.Fatalf("root spelling or parent content changed: %q, %q", root.Name, root.Content)
	}
	attributes := root.Attributes()
	if len(attributes) != 2 || string(attributes[0].Name) != "xmlns:X" || string(attributes[0].Value) != "urn:x" ||
		string(attributes[1].Name) != "X:Mode" || string(attributes[1].Value) != "on" {
		t.Fatalf("ordered lexical attributes = %+v", attributeValues(attributes))
	}
	children := root.Children()
	if len(children) != 3 || !slices.Equal(elementNames(children), []string{"C", "C", "D"}) || children[0] == children[1] {
		t.Fatalf("ordered distinct children = %q", elementNames(children))
	}
	for i, child := range children {
		if len(child.Content) != 0 || len(child.Children()) != 0 {
			t.Fatalf("child %d unexpectedly contains data: %+v", i, child)
		}
	}
}

func TestXMLTreePreservesRawLeafAndQuotedAttributeBytes(t *testing.T) {
	const entities = "&lt;&gt;&amp;&apos;&quot;&#065;&#x41;"
	for _, tc := range []struct{ name, text, want string }{
		{name: "leading and trailing mixed whitespace", text: " \t\r\nfirst\r\nlast \t", want: "first\r\nlast \t"},
		{name: "whitespace-only leaf", text: " \r\n\t", want: ""},
		{name: "UTF-8 counted bytes", text: "naïve", want: "naïve"},
		{name: "named and numeric spelling", text: entities, want: entities},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prefix = "<R a=' x y ' b=\"café\" c='' lexical=\"" + entities + "\">"
			wire := []byte(prefix + tc.text + "</R>")
			root := parseElement(t, wire)
			if !bytes.Equal(root.Content, []byte(tc.want)) || len(root.Content) != len(tc.want) {
				t.Fatalf("leaf = %q (%d bytes), want %q (%d bytes)", root.Content, len(root.Content), tc.want, len(tc.want))
			}
			if got := attributeValues(root.Attributes()); !slices.Equal(got, []string{"a= x y ", "b=café", "c=", "lexical=" + entities}) {
				t.Fatalf("quoted raw fields = %q", got)
			}
			if tc.text == entities {
				var decoded struct {
					Value string `xml:"lexical,attr"`
					Text  string `xml:",chardata"`
				}
				if err := xml.Unmarshal(wire, &decoded); err != nil {
					t.Fatal(err)
				}
				if decoded.Value != "<>&'\"AA" || decoded.Text != decoded.Value || decoded.Text == string(root.Content) {
					t.Fatalf("ordinary decoder = %+v, lexical content = %q", decoded, root.Content)
				}
			}
		})
	}
}

func TestXMLTreeBorrowedFieldsSurviveLaterParses(t *testing.T) {
	backing := []byte("<R a=\"x\">y</R>")
	root := parseElement(t, backing)
	if got := string(backing); got != "<R a=\"x\">y</R>" {
		t.Fatalf("input changed on successful parse: %q", got)
	}
	next := parseElement(t, []byte("<B/>"))
	broken := []byte("<C>")
	if failed, err := xmltree.Parse(broken); err == nil || failed != nil || string(broken) != "<C>" {
		t.Fatalf("failed parse changed data or published a result: %v, %v, %q", failed, err, broken)
	}
	if string(root.Name) != "R" || len(root.Attributes()) != 1 || string(root.Attributes()[0].Name) != "a" ||
		string(root.Attributes()[0].Value) != "x" || string(root.Content) != "y" {
		t.Fatal("later calls changed the first valid tree")
	}
	backing[1], backing[3], backing[6], backing[9] = 'Z', 'k', 'v', 'z'
	attr := root.Attributes()[0]
	if string(root.Name) != "Z" || string(attr.Name) != "k" || string(attr.Value) != "v" || string(root.Content) != "z" {
		t.Fatalf("borrowed fields did not reflect source mutation: %q, %q, %q, %q", root.Name, attr.Name, attr.Value, root.Content)
	}
	if string(next.Name) != "B" {
		t.Fatal("input mutation affected the independent parse")
	}
}

func TestXMLTreeFoldedEndTagAndUnsupportedInput(t *testing.T) {
	root := parseElement(t, []byte("<Pr:Root><Child>value</cHILD></pR:rOOT>"))
	if string(root.Name) != "Pr:Root" || string(root.Children()[0].Name) != "Child" {
		t.Fatal("folded end-tag matching changed opening spellings")
	}
	for _, tc := range []struct{ name, input string }{
		{name: "empty", input: ""},
		{name: "text", input: "text"},
		{name: "missing end", input: "<R>"},
		{name: "different end", input: "<R></S>"},
		{name: "different prefix", input: "<p:R></q:R>"},
		{name: "non-ASCII names are not case folded", input: "<é></É>"},
		{name: "multiple counted roots", input: "<R/><S/>"},
		{name: "counted zero is data", input: "<R/>\x00"},
		{name: "nonblank content outside root", input: "<R/>text"},
		{name: "unquoted value", input: "<R a=x/>"},
		{name: "duplicate exact attribute", input: "<R a='x' a='y'/>"},
		{name: "mixed content", input: "<R>before<C/>after</R>"},
		{name: "CDATA outside profile", input: "<R><![CDATA[text]]></R>"},
		{name: "DTD outside profile", input: "<!DOCTYPE R [<!ENTITY text 'replacement'>]><R>&text;</R>"},
		{name: "unsupported general reference", input: "<R>&unknown;</R>"},
		{name: "numeric out of XML range", input: "<R>&#0;</R>"},
		{name: "invalid UTF-8 data", input: "<R>\xff</R>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backing := []byte(tc.input)
			parsed, err := xmltree.Parse(backing)
			if err == nil || parsed != nil {
				t.Fatalf("Parse(%q) = %v, %v, want no root and an error", tc.input, parsed, err)
			}
			if string(backing) != tc.input {
				t.Fatalf("invalid input was modified: %q", backing)
			}
		})
	}
}

func TestXMLTreeFiniteParseBounds(t *testing.T) {
	for _, tc := range []struct{ name, wire string }{
		{name: "deep tree", wire: strings.Repeat("<a>", 257) + strings.Repeat("</a>", 257)},
		{name: "oversized text", wire: "<a>" + strings.Repeat("x", 1<<20) + "</a>"},
		{name: "too many elements below byte limit", wire: "<a>" + strings.Repeat("<b/>", 1<<16) + "</a>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if parsed, err := xmltree.Parse([]byte(tc.wire)); err == nil || parsed != nil {
				t.Fatalf("bounded parse returned %v, %v at %d bytes", parsed, err, len(tc.wire))
			}
		})
	}
}

func FuzzXMLTreeCountedLexicalRoundTrip(f *testing.F) {
	for _, wire := range []string{
		"<R/>",
		"<?xml version='1.0'?><X:R xmlns:X='urn:x'><C/><?p between?><D/></X:R>",
		"<R a=' x &amp; ' b='\"'> \tnaïve\r\n&#65; </r>",
		"<\u037f a='&#x10FFFF;'/>",
		"<Root><Child/></Root>trailing",
		"<Root a='&unknown;'/>",
	} {
		f.Add(wire)
	}
	f.Fuzz(func(t *testing.T, wire string) {
		if len(wire) > 8192 {
			return
		}
		backing := append([]byte(wire), 'G', 0)
		parsed, err := xmltree.Parse(backing[:len(wire)])
		if string(backing) != wire+"G\x00" {
			t.Fatal("counted parser changed backing storage")
		}
		if err != nil {
			if parsed != nil {
				t.Fatal("parser published a tree with its error")
			}
			return
		}
		if parsed == nil {
			t.Fatal("successful parse did not publish a root")
		}
		dst := bytes.Repeat([]byte{0xff}, 4*len(wire)+65)
		n, err := parsed.MarshalTo(dst[:len(dst)-1], false)
		if err != nil || n <= 0 || n >= len(dst) {
			t.Fatalf("parsed lexical tree failed to serialize: %d bytes, %v", n, err)
		}
		if dst[n] != 0xff || dst[len(dst)-1] != 0xff {
			t.Fatal("marshal disturbed the output boundary")
		}
		if reparsed, err := xmltree.Parse(dst[:n:n]); err != nil || !sameLexicalTree(parsed, reparsed) {
			t.Fatalf("lexical round-trip changed tree: %q -> %q, %v", wire, dst[:n], err)
		}
	})
}

func sameLexicalTree(a, b *xmltree.Element) bool {
	if a == nil || b == nil || !bytes.Equal(a.Name, b.Name) || !bytes.Equal(a.Content, b.Content) {
		return false
	}
	aa, ba := a.Attributes(), b.Attributes()
	if len(aa) != len(ba) {
		return false
	}
	for i := range aa {
		if !bytes.Equal(aa[i].Name, ba[i].Name) || !bytes.Equal(aa[i].Value, ba[i].Value) {
			return false
		}
	}
	ac, bc := a.Children(), b.Children()
	if len(ac) != len(bc) {
		return false
	}
	for i := range ac {
		if !sameLexicalTree(ac[i], bc[i]) {
			return false
		}
	}
	return true
}

func attributeValues(attributes []*xmltree.Attribute) []string {
	fields := make([]string, len(attributes))
	for i, attr := range attributes {
		fields[i] = fmt.Sprintf("%s=%s", attr.Name, attr.Value)
	}
	return fields
}

func elementNames(children []*xmltree.Element) []string {
	names := make([]string, len(children))
	for i, child := range children {
		names[i] = string(child.Name)
	}
	return names
}
