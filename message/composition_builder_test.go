package message

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/xmltree"
)

func TestCompositionBuilderPreservesFieldOrderAndText(t *testing.T) {
	value := Composition{Active: true, LastActive: "2026-03-19T13:45:00.001200+02:00",
		MediaHint: " \r\ntext/<plain> & 'other' \t\ufffd ", Refresh: "+00018446744073709551616"}
	wire, err := BuildCompositionXML(value)
	if err != nil {
		t.Fatal(err)
	}
	body, err := BuildCompositionBody(value)
	if err != nil {
		t.Fatal(err)
	}
	if media := body.MediaType(); !media.Match(compositionSIPMedia(), sip.MediaAllParameters) || !bytes.Equal(wire, body.Bytes()) {
		t.Fatalf("body media = %+v, equal XML = %t", media, bytes.Equal(wire, body.Bytes()))
	}
	decoder := xml.NewDecoder(bytes.NewReader(wire))
	var names, values []string
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if element, ok := token.(xml.StartElement); ok {
			if element.Name.Space != CompositionNamespace {
				t.Fatalf("unexpected namespace for %q: %q", element.Name.Local, element.Name.Space)
			}
			names = append(names, element.Name.Local)
			if element.Name.Local != "isComposing" {
				var text string
				if err := decoder.DecodeElement(&text, &element); err != nil {
					t.Fatal(err)
				}
				values = append(values, text)
			}
		}
	}
	if got := strings.Join(names, " "); got != "isComposing state lastactive contenttype refresh" {
		t.Fatalf("element order = %q", got)
	}
	if len(values) != 4 || values[0] != "active" || values[1] != value.LastActive || values[2] != value.MediaHint || values[3] != value.Refresh {
		t.Fatalf("field values = %q", values)
	}
}

func TestCompositionBuilderBoundsOutputAndRejectsIllegalCharacters(t *testing.T) {
	for _, hint := range []string{"text/plain\x00", "text/plain\uffff", "\xc3\x28"} {
		if wire, err := BuildCompositionXML(Composition{MediaHint: hint}); wire != nil || !errors.Is(err, ErrInvalidComposition) {
			t.Fatalf("invalid hint produced %q, %v", wire, err)
		}
	}
	base, err := BuildCompositionXML(Composition{HasMediaHint: true, Refresh: "+42"})
	if err != nil || !bytes.Contains(base, []byte("<contenttype></contenttype>")) || bytes.Contains(base, []byte("<refresh>")) {
		t.Fatalf("explicit empty hint and idle refresh produced %q, %v", base, err)
	}
	fit := xmltree.MaxInputBytes - len(base)
	wire, err := BuildCompositionXML(Composition{MediaHint: strings.Repeat("a", fit)})
	if err != nil || len(wire) != xmltree.MaxInputBytes {
		t.Fatalf("bounded document length = %d, %v", len(wire), err)
	}
	if wire, err = BuildCompositionXML(Composition{MediaHint: strings.Repeat("&", fit)}); wire != nil || !errors.Is(err, xmltree.ErrLimit) {
		t.Fatalf("oversized escaped document length = %d, %v", len(wire), err)
	}
}

func TestCompositionWriterUsesExactCountWithoutCallingApplicationWriter(t *testing.T) {
	body, err := BuildCompositionBody(Composition{Active: true})
	if err != nil {
		t.Fatal(err)
	}
	media := body.MediaType()
	media.Type = []byte("Application")
	media.Parameters = []sip.MediaParameter{{Name: []byte("charset"), Value: []byte("utf-8")}}
	withCharset, err := sip.NewBody(media, body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	want := body.Bytes()
	dst := bytes.Repeat([]byte{0xa5}, len(want)+1)
	if n, err := WriteCompositionBody(dst[:len(want)-1], withCharset); n != 0 || !errors.Is(err, io.ErrShortBuffer) || !bytes.Equal(dst, bytes.Repeat([]byte{0xa5}, len(dst))) {
		t.Fatalf("short write returned %d, %v and dst %x", n, err, dst)
	}
	if n, err := WriteCompositionBody(dst, withCharset); n != len(want) || err != nil || !bytes.Equal(dst[:n], want) || dst[n] != 0xa5 {
		t.Fatalf("bounded write returned %d, %v and dst %x", n, err, dst)
	}
	application, err := sip.NewApplicationBody(compositionSIPMedia(), sip.ApplicationBody{Write: func([]byte) (int, error) {
		t.Fatal("WriteCompositionBody invoked an application writer")
		return 0, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := WriteCompositionBody(dst, application); n != 0 || !errors.Is(err, ErrInvalidComposition) {
		t.Fatalf("application body returned %d, %v", n, err)
	}
}
