package message

import (
	"bytes"
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/xmltree"
)

func FuzzParseComposition(f *testing.F) {
	const root = `<isComposing xmlns="urn:ietf:params:xml:ns:im-iscomposing">`
	f.Add([]byte(""))
	f.Add([]byte(root + "<state>active</state><refresh>1</refresh></isComposing>"))
	f.Add([]byte(root + "<state>idle</state><contenttype>text/plain &amp; text/html</contenttype></isComposing>"))
	f.Add([]byte(root + "<state>idle</state><refresh>0</refresh></isComposing>"))
	f.Add([]byte(root + "<state>other</state><x:item xmlns:x=\"urn:test\">a<x:value/>b</x:item></isComposing>"))
	f.Add([]byte(`<𐐀:isComposing xmlns:𐐀="urn:ietf:params:xml:ns:im-iscomposing"><𐐀:state>active</𐐀:state><Ͽ xmlns="urn:test">a<b/>c</Ͽ></𐐀:isComposing>`))
	f.Fuzz(func(t *testing.T, data []byte) {
		original := bytes.Clone(data)
		got, err := ParseComposition(data[:len(data):len(data)])
		if !bytes.Equal(data, original) {
			t.Fatal("parsing modified the counted input")
		}
		if err != nil {
			return
		}
		wire, err := BuildCompositionXML(got)
		if err != nil {
			if errors.Is(err, xmltree.ErrLimit) {
				return
			}
			t.Fatalf("building a parsed indication: %v", err)
		}
		if !got.Active {
			got.Refresh = ""
		}
		decoded, err := ParseComposition(wire)
		if err != nil || decoded != got {
			t.Fatalf("composition round trip: got %+v and %v, want %+v", decoded, err, got)
		}
	})
}
