package xmltree

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"testing"
)

func TestMarshalLexicalQuoteSelectionAndGuardBytes(t *testing.T) {
	root, err := NewElement([]byte("𐀀:Mark"))
	if err != nil {
		t.Fatal(err)
	}
	root.Content = []byte("naïve &lt;&#00065;&#x00041;\r\n")
	for _, field := range []struct{ name, value string }{
		{"xmlns:𐀀", "urn:example"},
		{"z", "café \"text\" &amp;&#x41;"},
		{"a", "déjà 'vu' &quot;"},
		{"empty", ""},
	} {
		attribute, err := NewAttribute([]byte(field.name), []byte(field.value))
		if err != nil {
			t.Fatal(err)
		}
		if err := root.AppendAttribute(attribute); err != nil {
			t.Fatal(err)
		}
	}
	xmlBody := []byte("<𐀀:Mark xmlns:𐀀=\"urn:example\" z='café \"text\" &amp;&#x41;' a=\"déjà 'vu' &quot;\" empty=\"\">naïve &lt;&#00065;&#x00041;\r\n</𐀀:Mark>")
	for _, declaration := range []bool{false, true} {
		want := xmlBody
		if declaration {
			want = append([]byte(xml.Header), xmlBody...)
		}
		storage := bytes.Repeat([]byte{0xA5}, len(want)+7)
		got, err := root.MarshalTo(storage, declaration)
		if err != nil || got != len(want) || !bytes.Equal(storage[:got], want) {
			t.Fatalf("declaration=%t, written = %d, %v, %q, want %q", declaration, got, err, storage[:got], want)
		}
		if !bytes.Equal(storage[got:], bytes.Repeat([]byte{0xA5}, 7)) {
			t.Fatalf("overwrite past successful output: %x", storage[got:])
		}
		short := len(want) - 1
		clear(storage[:short])
		storage[short] = 0xA5
		if n, err := root.MarshalTo(storage[:short], declaration); n != 0 || !errors.Is(err, io.ErrShortBuffer) {
			t.Fatalf("short destination = %d, %v", n, err)
		}
		if !bytes.Equal(storage[short:], bytes.Repeat([]byte{0xA5}, 8)) {
			t.Fatalf("overwrite past short destination: %x", storage[short:])
		}
	}
}

func TestMarshalRejectsMalformedLexicalFields(t *testing.T) {
	for _, tc := range []struct {
		name      string
		content   string
		attribute bool
	}{
		{name: "unknown entity", content: "&unknown;"},
		{name: "bare ampersand", content: "stand & deliver"},
		{name: "bare angle bracket", content: "<"},
		{name: "character data closes CDATA", content: "]]>"},
		{name: "character reference without digits", content: "&#;"},
		{name: "uppercase hex introducer", content: "&#X41;"},
		{name: "UTF-8 invalid", content: "\xff"},
		{name: "numeric surrogate", content: "&#xD800;"},
		{name: "numeric exceeds Unicode", content: "&#1114112;"},
		{name: "decimal overflows integer", content: "&#10000000000000000000000;"},
		{name: "numeric disallowed control", content: "&#x1;"},
		{name: "both literal quote types", content: "'\"", attribute: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := &Element{Name: []byte("Root")}
			if tc.attribute {
				err := root.AppendAttribute(&Attribute{Name: []byte("name"), Value: []byte(tc.content)})
				if err != nil {
					t.Fatal(err)
				}
			} else {
				root.Content = []byte(tc.content)
			}
			if n, err := root.MarshalTo(make([]byte, 128), false); n != 0 || !errors.Is(err, ErrInvalidXML) {
				t.Fatalf("malformed field = %d, %v", n, err)
			}
		})
	}
}

func TestMarshalValidatesTreeDepthAndExactAttributeNames(t *testing.T) {
	e := &Element{Name: []byte("R")}
	for _, name := range []string{"Mode", "mode", "Mode"} {
		if err := e.AppendAttribute(&Attribute{Name: []byte(name)}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := e.MarshalTo(make([]byte, 128), false); n != 0 || !errors.Is(err, ErrInvalidXML) {
		t.Fatalf("duplicate attribute = %d, %v", n, err)
	}

	root := &Element{Name: []byte("R")}
	leaf := root
	for range maxXMLDepth - 1 {
		child := &Element{Name: []byte("R")}
		if err := leaf.AppendChild(child); err != nil {
			t.Fatal(err)
		}
		leaf = child
	}
	dst := make([]byte, maxXMLDepth*7)
	if n, err := root.MarshalTo(dst, false); err != nil || n != 7*(maxXMLDepth-1)+4 {
		t.Fatalf("maximum depth = %d, %v", n, err)
	}
	if err := leaf.AppendChild(&Element{Name: []byte("R")}); err != nil {
		t.Fatal(err)
	}
	if n, err := root.MarshalTo(dst, false); n != 0 || !errors.Is(err, ErrLimit) {
		t.Fatalf("excessive depth = %d, %v", n, err)
	}
}
