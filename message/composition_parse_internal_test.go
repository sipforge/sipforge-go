package message

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/xmltree"
)

func TestCompositionParseUnicodeNamesAndMixedExtensionContent(t *testing.T) {
	input := []byte("<?xml version='1.0' encoding='UTF-8'?><?𐐀 data?>" +
		"<𐐀:isComposing xmlns:𐐀='" + CompositionNamespace + "' xmlns:n0='urn:fields' xmlns:N0='urn:extension'>" +
		"<𐐀:state>active</𐐀:state><𐐀:contenttype><![CDATA[text/☃ & note]]></𐐀:contenttype>" +
		"<N0:𐐁 n0:𐐂='one' N0:𐐂='two' xmlns:𐐀='urn:other'>" +
		"before &amp; <𐐀:state 𐐀:𐐂='&#x10FFF;'>idle</𐐀:state> after <𐐀:𐐁/></N0:𐐁></𐐀:isComposing>")
	got, err := ParseComposition(input)
	if err != nil {
		t.Fatal(err)
	}
	clear(input)
	want := Composition{Active: true, MediaHint: "text/☃ & note", HasMediaHint: true}
	if got != want {
		t.Fatalf("composition = %+v, want %+v", got, want)
	}
}

func TestCompositionParseSyntaxDetails(t *testing.T) {
	const root = "<isComposing xmlns='" + CompositionNamespace + "'>"
	const minimal = root + "<state>active</state></isComposing>"
	for _, test := range []struct {
		name string
		wire string
	}{
		{"second root after semantic error", "<wrong/><anotherRoot/>"},
		{"bad content after semantic error", "<wrong/><!-- invalid -- comment -->"},
		{"invalid declaration order", "<?xml encoding='UTF-8' version='1.0'?>" + minimal},
		{"misplaced declaration", " <?xml version='1.0'?>" + minimal},
		{"reference outside root", "&#x20;" + minimal},
		{"CDATA outside root", "<![CDATA[ ]]>" + minimal},
		{"adjacent attributes", "<isComposing xmlns='" + CompositionNamespace + "'xmlns:f='urn:other'><state>idle</state></isComposing>"},
		{"surrogate character reference", root + "<state>&#xD800;</state></isComposing>"},
		{"surrogate attribute reference", root + "<state>idle</state><f:x xmlns:f='urn:other' a='&#55296;'/></isComposing>"},
		{"processing instruction separator", "<?application=value?>" + minimal},
		{"processing instruction QName", "<?f:application data?>" + minimal},
		{"Unicode QName mismatch",
			"<𐐀:isComposing xmlns:𐐀='" + CompositionNamespace + "' xmlns:𐐁='" + CompositionNamespace + "'>" +
				"<𐐀:state>active</𐐁:state></𐐀:isComposing>"},
		{"Unicode duplicate expanded attributes",
			"<𐐀:isComposing xmlns:𐐀='" + CompositionNamespace + "' xmlns:a='urn:example:fields' xmlns:b='urn:example:&#x66;ields'>" +
				"<𐐀:state>idle</𐐀:state><a:x a:𐐁='one' b:𐐁='two'/></𐐀:isComposing>"},
		{"Unicode undeclared attribute prefix",
			root + "<state>idle</state><f:x xmlns:f='urn:other' 𐐀:𐐁='undeclared'/></isComposing>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := ParseComposition([]byte(test.wire))
			if got != (Composition{}) || !errors.Is(err, xmltree.ErrInvalidXML) || errors.Is(err, ErrInvalidComposition) {
				t.Fatalf("composition = %+v, error = %v, want only XML syntax error", got, err)
			}
		})
	}
}
