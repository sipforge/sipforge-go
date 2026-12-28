package message_test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"math/big"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/message"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/xmltree"
)

const compositionNamespace = "urn:ietf:params:xml:ns:im-iscomposing"
const compositionRootStart = `<isComposing xmlns="` + compositionNamespace + `">`
const compositionRootEnd = "</isComposing>"
const compositionRootMedia = "application/im-iscomposing+xml"

func compositionXML(children string) string {
	return compositionRootStart + children + compositionRootEnd
}

type compositionChild struct {
	XMLName xml.Name
	Text    string `xml:",chardata"`
}

func inspectCompositionWire(t *testing.T, data []byte, expected ...compositionChild) {
	t.Helper()
	var doc struct {
		XMLName  xml.Name
		Children []compositionChild `xml:",any"`
	}
	if !utf8.Valid(data) {
		t.Fatalf("wire is not UTF-8: %q", data)
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("independent XML parser rejected the output: %v\n%s", err, data)
	}
	if doc.XMLName != (xml.Name{Space: compositionNamespace, Local: "isComposing"}) {
		t.Fatalf("root = %+v", doc.XMLName)
	}
	if !slices.Equal(doc.Children, expected) {
		t.Fatalf("ordered direct XML children = %+v, want %+v", doc.Children, expected)
	}
}

func qualifiedChild(name, text string) compositionChild {
	return compositionChild{xml.Name{Space: compositionNamespace, Local: name}, text}
}

func requireCompositionMedia(t *testing.T, body *sip.Body) {
	t.Helper()
	if body == nil {
		t.Fatal("no SIP body")
	}
	media := body.MediaType()
	if got := string(media.Type) + "/" + string(media.Subtype); got != compositionRootMedia || len(media.Parameters) != 0 {
		t.Fatalf("composition media = %q with parameters %q", got, media.Parameters)
	}
}

func TestCompositionEquivalentWireAndRFCFieldOrder(t *testing.T) {
	originalHint := []byte("application/vnd.a&b <caption> \"quoted\" 'π'\t\r\n")
	value := message.Composition{
		Active: true, LastActive: "2026-03-19T13:45:00+02:00", HasMediaHint: true,
		MediaHint: string(originalHint), Refresh: "1",
	}
	standalone, err := message.BuildCompositionXML(value)
	if err != nil {
		t.Fatal(err)
	}
	body, err := message.BuildCompositionBody(value)
	if err != nil {
		t.Fatal(err)
	}
	clear(originalHint)
	requireCompositionMedia(t, body)
	if !bytes.Equal(standalone, body.Bytes()) {
		t.Fatalf("standalone XML and body differ:\n%s\n%s", standalone, body.Bytes())
	}
	inspectCompositionWire(t, standalone,
		qualifiedChild("state", "active"),
		qualifiedChild("lastactive", value.LastActive),
		qualifiedChild("contenttype", value.MediaHint),
		qualifiedChild("refresh", "1"),
	)
	if parsed, err := message.ParseComposition(body.Bytes()); err != nil || parsed != value {
		t.Fatalf("round-trip body = %+v, %v", parsed, err)
	}

	// Editing one owned wire result must not alter a separately built body.
	clear(standalone)
	if parsed, err := message.ParseComposition(body.Bytes()); err != nil || parsed != value {
		t.Fatalf("owned body after reusing standalone buffer = %+v, %v", parsed, err)
	}
}

func TestCompositionConstructsOnlySuppliedOptionalValues(t *testing.T) {
	for _, test := range []struct {
		name      string
		value     message.Composition
		children  []compositionChild
		effective message.Composition
	}{
		{
			name:     "minimal idle",
			children: []compositionChild{qualifiedChild("state", "idle")},
		},
		{
			name:      "minimal active carries no duration fallback",
			value:     message.Composition{Active: true},
			children:  []compositionChild{qualifiedChild("state", "active")},
			effective: message.Composition{Active: true},
		},
		{
			name:      "idle includes media hint and omits refresh",
			value:     message.Composition{MediaHint: "text/plain", HasMediaHint: true, Refresh: "40"},
			children:  []compositionChild{qualifiedChild("state", "idle"), qualifiedChild("contenttype", "text/plain")},
			effective: message.Composition{MediaHint: "text/plain", HasMediaHint: true},
		},
		{
			name:      "present but empty content type",
			value:     message.Composition{HasMediaHint: true, Active: true},
			children:  []compositionChild{qualifiedChild("state", "active"), qualifiedChild("contenttype", "")},
			effective: message.Composition{HasMediaHint: true, Active: true},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire, err := message.BuildCompositionXML(test.value)
			if err != nil {
				t.Fatal(err)
			}
			inspectCompositionWire(t, wire, test.children...)
			if parsed, err := message.ParseComposition(wire); err != nil || parsed != test.effective {
				t.Fatalf("parsed %+v, %v, want %+v", parsed, err, test.effective)
			}
		})
	}
}

func TestCompositionParsesExactInputAndOwnsResults(t *testing.T) {
	const wire = `<?xml version="1.0" encoding="UTF-8"?><c:isComposing xmlns:c="` + compositionNamespace + `">` +
		`<c:state>idle</c:state><c:lastactive>2026-03-19T13:45:00+02:00</c:lastactive>` +
		`<c:contenttype/><c:refresh>40</c:refresh></c:isComposing>`
	for _, test := range []struct{ name, following string }{
		{"exact allocated span", ""},
		{"nonzero guard", "\xff"},
		{"following SIP message", "SIP/2.0 200 OK\r\nContent-Length: 0\r\n\r\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := []byte(wire + test.following)
			first, err := message.ParseComposition(input[:len(wire):len(wire)])
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(input, []byte(wire+test.following)) {
				t.Fatal("parser modified its input or the following bytes")
			}
			clear(input)
			second, err := message.ParseComposition([]byte(compositionXML(
				"<state>active</state><contenttype>text/markdown&amp;xml</contenttype><refresh>1</refresh>")))
			if err != nil || second != (message.Composition{Active: true, HasMediaHint: true, MediaHint: "text/markdown&xml", Refresh: "1"}) {
				t.Fatalf("second indication = %+v, %v", second, err)
			}
			want := message.Composition{HasMediaHint: true, LastActive: "2026-03-19T13:45:00+02:00", Refresh: "40"}
			if first != want {
				t.Fatalf("earlier result after source reuse = %+v, want %+v", first, want)
			}
		})
	}

	source := []byte(compositionXML("<state>active</state><contenttype>first&#x26;only</contenttype>"))
	first, err := message.ParseComposition(source)
	if err != nil {
		t.Fatal(err)
	}
	clear(source)
	if !first.HasMediaHint || first.MediaHint != "first&only" {
		t.Fatalf("decoded media hint retained a dependency on input: %+v", first)
	}
}

func TestCompositionAcceptsScopedForeignMixedExtensions(t *testing.T) {
	wire := `<c:isComposing xmlns:c="` + compositionNamespace + `" xmlns:e="urn:example:events">` +
		`<c:state>act&#105;ve</c:state><contenttype xmlns="` + compositionNamespace + `">text/plain</contenttype>` +
		`<c:refresh>1</c:refresh><e:state>idle</e:state><e:mixed xmlns:c="urn:example:shadow">` +
		`A &amp; B<c:refresh>0</c:refresh> tail <![CDATA[<&]]><!-- ignored -->` +
		`</e:mixed></c:isComposing>`
	want := message.Composition{Active: true, HasMediaHint: true, MediaHint: "text/plain", Refresh: "1"}
	if got, err := message.ParseComposition([]byte(wire)); err != nil || got != want {
		t.Fatalf("qualified fields with foreign extensions = %+v, %v", got, err)
	}
	for _, token := range []string{"paused", "Active", "idle"} {
		t.Run(token, func(t *testing.T) {
			got, err := message.ParseComposition([]byte(compositionXML("<state>" + token + "</state>")))
			if err != nil || got != (message.Composition{}) {
				t.Fatalf("present state %q = %+v, %v", token, got, err)
			}
		})
	}
}

func TestCompositionXMLSchemaDateAndPositiveInteger(t *testing.T) {
	const huge = "1844674407370955161600010000000000000001"
	value := message.Composition{
		Active: true, Refresh: huge, LastActive: "2400-02-29T24:00:00.000-14:00",
	}
	wire, err := message.BuildCompositionXML(value)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := message.ParseComposition(wire); err != nil || got != value {
		t.Fatalf("large numeric interval and lexical time = %+v, %v", got, err)
	}

	for _, date := range []string{
		"2026-03-19T13:45:00+02:00",
		"2024-02-29T00:00:00.1234000Z",
		"2000-02-29T00:00:00",
		"10000-01-01T10:00:00+14:00",
		"-0001-02-28T00:00:00-03:30",
	} {
		t.Run(date, func(t *testing.T) {
			got, err := message.ParseComposition([]byte(compositionXML(
				"<state>active</state><lastactive>" + date + "</lastactive><refresh> +0001 </refresh>")))
			if err != nil || got.LastActive != date || !got.Active {
				t.Fatalf("valid dateTime %q = %+v, %v", date, got, err)
			}
			seconds, ok := new(big.Int).SetString(got.Refresh, 10)
			if !ok || seconds.Cmp(big.NewInt(1)) != 0 {
				t.Fatalf("XML Schema positiveInteger value for signed leading zeros = %q", got.Refresh)
			}
		})
	}
}

func TestCompositionSeparatesXMLSyntaxFromInvalidIndications(t *testing.T) {
	for _, test := range []struct{ name, xml string }{
		{"empty input", ""},
		{"unclosed root", compositionRootStart + "<state>active</state>"},
		{"mismatched case", compositionRootStart + "<state>active</State>" + compositionRootEnd},
		{"truncated reference", compositionXML("<state>active</state><contenttype>a&amp</contenttype>")},
		{"bad declaration", `<?xml version="1.1"?>` + compositionXML("<state>active</state>")},
		{"multiple roots", compositionXML("<state>active</state>") + "<more/>"},
		{"undefined prefix", compositionXML("<state>active</state><e:extra/>")},
		{"duplicate expanded attribute", compositionXML(`<state xmlns:a="urn:example:a" xmlns:b="urn:example:a" a:k="1" b:k="2">active</state>`)},
		{"invalid codepoint", compositionXML("<state>active</state><contenttype>&#0;</contenttype>")},
		{"syntax after invalid root", "<wrong><unclosed></wrong>"},
	} {
		t.Run("XML "+test.name, func(t *testing.T) {
			got, err := message.ParseComposition([]byte(test.xml))
			if !errors.Is(err, xmltree.ErrInvalidXML) || errors.Is(err, message.ErrInvalidComposition) || got != (message.Composition{}) {
				t.Fatalf("XML failure = %+v, %v", got, err)
			}
		})
	}
	for _, test := range []struct{ name, xml string }{
		{"no root namespace", "<isComposing><state>active</state></isComposing>"},
		{"foreign root namespace", `<isComposing xmlns="urn:example:foreign"><state>active</state></isComposing>`},
		{"wrong root case", `<IsComposing xmlns="` + compositionNamespace + `"><state>active</state></IsComposing>`},
		{"nested state", compositionXML(`<e:info xmlns:e="urn:example:extension"><state>active</state></e:info>`)},
		{"foreign state only", compositionXML(`<e:state xmlns:e="urn:example:extension">active</e:state>`)},
		{"wrong field case", compositionXML("<State>active</State>")},
		{"duplicate state", compositionXML("<state>active</state><state>idle</state>")},
		{"duplicate refresh", compositionXML("<state>active</state><refresh>1</refresh><refresh>2</refresh>")},
		{"ordered lastactive", compositionXML("<state>active</state><refresh>1</refresh><lastactive>2026-03-19T13:45:00Z</lastactive>")},
		{"extension between standard fields", compositionXML(`<state>active</state><e:extra xmlns:e="urn:example:extension"/><refresh>1</refresh>`)},
		{"unqualified extension", compositionXML(`<state>active</state><extra xmlns=""/>`)},
		{"unrecognized qualified field", compositionXML("<state>active</state><extension/>")},
		{"zero refresh", compositionXML("<state>active</state><refresh>0</refresh>")},
		{"zero refresh with sign and zeros", compositionXML("<state>active</state><refresh>+000</refresh>")},
		{"negative refresh", compositionXML("<state>active</state><refresh>-1</refresh>")},
		{"fractional refresh", compositionXML("<state>active</state><refresh>1.5</refresh>")},
		{"incomplete time", compositionXML("<state>active</state><lastactive>yesterday</lastactive>")},
		{"non-leap date", compositionXML("<state>active</state><lastactive>1900-02-29T00:00:00Z</lastactive>")},
		{"invalid maximum offset", compositionXML("<state>active</state><lastactive>2026-03-19T13:45:00+14:01</lastactive>")},
		{"nonzero hour 24 minutes", compositionXML("<state>active</state><lastactive>2026-03-19T24:01:00Z</lastactive>")},
	} {
		t.Run("indication "+test.name, func(t *testing.T) {
			got, err := message.ParseComposition([]byte(test.xml))
			if !errors.Is(err, message.ErrInvalidComposition) || errors.Is(err, xmltree.ErrInvalidXML) || got != (message.Composition{}) {
				t.Fatalf("indication failure = %+v, %v", got, err)
			}
		})
	}
}

func TestCompositionConstructionRejectsIllegalValuesAndBoundsEscaping(t *testing.T) {
	for _, test := range []struct {
		name string
		data message.Composition
	}{
		{"invalid UTF-8", message.Composition{MediaHint: "text/\xff", HasMediaHint: true}},
		{"NUL media hint", message.Composition{MediaHint: "text/\x00", HasMediaHint: true}},
		{"invalid activity date", message.Composition{LastActive: "2023-02-29T00:00:00Z"}},
		{"zero refresh", message.Composition{Active: true, Refresh: "0"}},
		{"negative refresh", message.Composition{Active: true, Refresh: "-1"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if data, err := message.BuildCompositionXML(test.data); data != nil || !errors.Is(err, message.ErrInvalidComposition) {
				t.Fatalf("invalid construction returned %v, %v", data, err)
			}
			if body, err := message.BuildCompositionBody(test.data); body != nil || !errors.Is(err, message.ErrInvalidComposition) {
				t.Fatalf("invalid body construction returned %v, %v", body, err)
			}
		})
	}
	largeHint := strings.Repeat("<", xmltree.MaxInputBytes/4)
	if wire, err := message.BuildCompositionXML(message.Composition{MediaHint: largeHint, HasMediaHint: true}); wire != nil || !errors.Is(err, xmltree.ErrLimit) {
		t.Fatalf("escaped content exceeds XML budget: %d bytes, %v", len(wire), err)
	}
	oversized := []byte(compositionXML("<state>active</state><contenttype>" +
		strings.Repeat("a", xmltree.MaxInputBytes) + "</contenttype>"))
	if got, err := message.ParseComposition(oversized); got != (message.Composition{}) || !errors.Is(err, xmltree.ErrLimit) {
		t.Fatalf("oversized input returned %+v, %v", got, err)
	}
}

func TestCompositionCopiedBodyRendersToExactBoundedDestination(t *testing.T) {
	hint := []byte("text/x-custom&xml")
	value := message.Composition{Active: true, MediaHint: string(hint), HasMediaHint: true}
	makeCopy := func() *sip.Body {
		t.Helper()
		original, err := message.BuildCompositionBody(value)
		if err != nil {
			t.Fatal(err)
		}
		clear(hint)
		copy, err := original.Clone()
		if err != nil {
			t.Fatal(err)
		}
		return copy
	}
	body := makeCopy()
	requireCompositionMedia(t, body)
	short := []byte{0xab, 0xbc, 0xcd}
	if n, err := message.WriteCompositionBody(short[1:2:2], body); n != 0 || !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("one-byte body render = %d, %v", n, err)
	}
	if !bytes.Equal(short, []byte{0xab, 0xbc, 0xcd}) {
		t.Fatalf("short render touched its destination or guards: %x", short)
	}

	length := len(body.Bytes())
	exact := bytes.Repeat([]byte{0x5a}, length+3)
	if n, err := message.WriteCompositionBody(exact[1:1+length:1+length], body); n != length || err != nil {
		t.Fatalf("exact body render = %d, %v, want %d", n, err, length)
	}
	if exact[0] != 0x5a || !bytes.Equal(exact[1+length:], []byte{0x5a, 0x5a}) {
		t.Fatal("exact render overwrote a neighboring byte")
	}
	if got, err := message.ParseComposition(exact[1 : 1+length]); err != nil || got != value {
		t.Fatalf("cloned bounded render = %+v, %v", got, err)
	}
	if n, err := message.WriteCompositionBody(exact[1:], body); n != length || err != nil || !bytes.Equal(exact[1+length:], []byte{0x5a, 0x5a}) {
		t.Fatalf("render into oversized buffer = %d, %v, suffix %x", n, err, exact[1+length:])
	}
}

func TestCompositionBodyOfflineSIPRoundTrip(t *testing.T) {
	const skeleton = "MESSAGE sip:reader@example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP writer.example.test;branch=z9hG4bK-compose\r\nMax-Forwards: 70\r\n" +
		"From: <sip:writer@example.test>;tag=writer\r\nTo: <sip:reader@example.test>\r\n" +
		"Call-ID: composing@example.test\r\nCSeq: 1 MESSAGE\r\nContent-Length: 0\r\n\r\n"
	draft, err := sip.Parse([]byte(skeleton))
	if err != nil {
		t.Fatal(err)
	}
	request, err := draft.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, removed, err := request.RemoveHeaderByType(sip.HeaderContentLength, 0); err != nil || !removed {
		t.Fatalf("remove placeholder Content-Length = %t, %v", removed, err)
	}
	value := message.Composition{Active: true}
	body, err := message.BuildCompositionBody(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := request.SetBody(body); err != nil {
		t.Fatal(err)
	}
	capacity, err := request.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, capacity)
	n, err := request.WriteToBuffer(wire)
	if err != nil {
		t.Fatal(err)
	}
	received, err := sip.Parse(wire[:n:n])
	if err != nil {
		t.Fatal(err)
	}
	requireCompositionMedia(t, received.Body())
	if !bytes.Equal(received.Body().Bytes(), body.Bytes()) {
		t.Fatal("offline SIP serialization changed the composition entity")
	}
	if got, err := message.ParseComposition(received.Body().Bytes()); err != nil || got != value {
		t.Fatalf("minimal active SIP body = %+v, %v", got, err)
	}
}

func TestCompositionAcceptsXML10FifthEditionQualifiedNames(t *testing.T) {
	// U+10400 and U+037F are XML 1.0 Fifth Edition name-start characters.
	const wire = `<?xml version="1.0" encoding="UTF-8"?>` +
		`<𐐀:isComposing xmlns:𐐀="` + compositionNamespace + `" xmlns:e="urn:example:outer" xmlns:i="urn:example:shadow">` +
		`<𐐀:state>active</𐐀:state><𐐀:contenttype>text/plain 𐐀:Ϳ</𐐀:contenttype>` +
		`<e:Ϳ e:𐐀="value 𐐀:Ϳ" xmlns:𐐀="urn:example:shadow" xmlns:Ϳ="urn:example:inner">` +
		`mixed <𐐀:Ϳ Ϳ:𐐀="another &amp; value">content</𐐀:Ϳ><Ϳ:𐐀/> tail` +
		`</e:Ϳ><e:tail 𐐀:Ϳ="root binding restored" i:Ϳ="independent expanded name"/></𐐀:isComposing>`
	t.Run("scoped qualified names", func(t *testing.T) {
		source := []byte(wire + "\xff")
		want := message.Composition{Active: true, HasMediaHint: true, MediaHint: "text/plain 𐐀:Ϳ"}
		got, err := message.ParseComposition(source[:len(wire):len(wire)])
		if err != nil || got != want {
			t.Fatalf("composition with XML 1.0 Fifth Edition names = %+v, %v", got, err)
		}
		if !bytes.Equal(source, []byte(wire+"\xff")) {
			t.Fatal("parser changed XML names, text or the following byte")
		}
	})
	t.Run("mismatched original name", func(t *testing.T) {
		mismatched := strings.Replace(wire, "</𐐀:Ϳ>", "</Ϳ:Ϳ>", 1)
		got, err := message.ParseComposition([]byte(mismatched))
		if got != (message.Composition{}) || !errors.Is(err, xmltree.ErrInvalidXML) || errors.Is(err, message.ErrInvalidComposition) {
			t.Fatalf("mismatched qualified names = %+v, %v", got, err)
		}
	})
}
