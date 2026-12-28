package presence

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/xmltree"
)

func TestXPIDFNewDerivesMethodAndOwnsEditableAddresses(t *testing.T) {
	simple, err := NewXPIDF("sip:alice@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(simple.PresentityURI()); got != "sip:alice@example.test;method=SUBSCRIBE" {
		t.Fatalf("initial presentity URI = %q", got)
	}
	if got := string(simple.AddressURI()); got != "sip:alice@example.test" || !simple.BasicOpen() || len(simple.AtomID()) == 0 {
		t.Fatalf("initial address = %q, status open=%t, atom ID=%q", got, simple.BasicOpen(), simple.AtomID())
	}

	const input = "sips:a%6Cice?hint;key@[2001:db8::1]:05061;transport=tls;M%65THOD=INVITE?method=INFO&priority=urgent"
	doc, err := NewXPIDF(input)
	if err != nil {
		t.Fatal(err)
	}
	address, err := decodePIDFText(doc.AddressURI())
	if err != nil || address != input || !bytes.Contains(doc.AddressURI(), []byte("&amp;")) {
		t.Fatalf("address URI changed: lexical=%q semantic=%q err=%v", doc.AddressURI(), address, err)
	}
	presentity, err := decodePIDFText(doc.PresentityURI())
	if err != nil {
		t.Fatal(err)
	}
	const wantPresentity = "sips:a%6Cice?hint;key@[2001:db8::1]:05061;transport=tls;method=SUBSCRIBE?method=INFO&priority=urgent"
	if presentity != wantPresentity {
		t.Fatalf("presentity spelling = %q, want %q", presentity, wantPresentity)
	}
	parsed, err := sip.ParseSIPURI([]byte(presentity), sip.SIPURIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := parsed.Components()
	var methods int
	for _, parameter := range snapshot.Parameters {
		if bytes.EqualFold(parameter.Name, []byte("method")) {
			methods++
			if !parameter.HasValue || string(parameter.Value) != "SUBSCRIBE" {
				t.Fatalf("unexpected method parameter: %+v", parameter)
			}
		}
	}
	if methods != 1 || snapshot.Scheme != sip.SchemeSIPS || !snapshot.HasPort || snapshot.Port != 5061 ||
		string(snapshot.User) != "alice?hint;key" || len(snapshot.Headers) != 2 ||
		!bytes.EqualFold(snapshot.Headers[0].Name, []byte("method")) ||
		string(snapshot.Headers[0].Value) != "INFO" || string(snapshot.Headers[1].Value) != "urgent" {
		t.Fatalf("derived presentity lost URI semantics: %q, %+v", presentity, snapshot)
	}

	const edited = "sip:desk@example.test?subject=one&priority=normal"
	if err := doc.SetURI(edited); err != nil {
		t.Fatal(err)
	}
	if err := doc.SetBasic(false); err != nil || doc.BasicOpen() {
		t.Fatalf("setting closed status = %v, open=%t", err, doc.BasicOpen())
	}
	for _, value := range [][]byte{doc.PresentityURI(), doc.AddressURI()} {
		text, err := decodePIDFText(value)
		if err != nil || text != edited {
			t.Fatalf("SetURI stored %q, want %q; %v", text, edited, err)
		}
	}
	before := bytes.Clone(doc.AddressURI())
	if err := doc.SetURI("not a URI"); !errors.Is(err, ErrInvalidXPIDF) ||
		!bytes.Equal(doc.PresentityURI(), before) || !bytes.Equal(doc.AddressURI(), before) {
		t.Fatalf("invalid update changed the selected record: %v", err)
	}
	doc.PresentityURI()[0] = 'S'
	if !bytes.Equal(doc.AddressURI(), before) {
		t.Fatal("edited URI attributes share mutable storage")
	}
	if doc, err := NewXPIDF("mailto:alice@example.test"); doc != nil || !errors.Is(err, ErrInvalidXPIDF) {
		t.Fatalf("non-SIP constructor input yielded doc=%v, error=%v", doc, err)
	}
	if doc, err := NewXPIDF("sip:alice@example.test;method=INVITE;M%65THOD=BYE"); doc != nil || !errors.Is(err, ErrInvalidXPIDF) {
		t.Fatalf("duplicate method parameters yielded doc=%v, error=%v", doc, err)
	}
	const escaped = "sip:alice%2Fdesk@example.test:0"
	lexical, err := NewXPIDF(escaped)
	if err != nil {
		t.Fatal(err)
	}
	if string(lexical.AddressURI()) != escaped || string(lexical.PresentityURI()) != escaped+";method=SUBSCRIBE" {
		t.Fatalf("escaped user or explicit zero port changed: address=%q presentity=%q", lexical.AddressURI(), lexical.PresentityURI())
	}
	const headerOnly = "sip:alice?cue;flags@example.test?method=INFO"
	const withParameter = "sip:alice?cue;flags@example.test;method=SUBSCRIBE?method=INFO"
	doc, err = NewXPIDF(headerOnly)
	if err != nil || string(doc.PresentityURI()) != withParameter {
		t.Fatalf("URI without a method parameter: doc=%v, error=%v", doc, err)
	}
}

func TestXPIDFSelectsFirstUnqualifiedRecordAndOwnsDecodedResult(t *testing.T) {
	const input = `<presence xmlns:e="urn:example:legacy">
<e:presentity uri="pres:ignored@example.test"/><presentity uri="sip:alice@example.test;method=SUBSCRIBE?subject=one&amp;priority=urgent"/>
<atom xmlns="urn:example:legacy" atomid="ignored"><address uri="sip:ignored@example.test"><status status="open"/></address></atom>
<atom id="Legacy&#49;"><e:address uri="sip:ignored@example.test"/><address uri="sip:first@example.test"><e:status status="open"/><status status="inuse"/></address>
<address uri="sip:second@example.test"><status status="open"/></address></atom>
<atom atomid="Later"><address uri="sip:later@example.test"><status status="open"/></address></atom>
</presence>`
	wire := []byte(input)
	raw, err := ParseXPIDF(wire)
	if err != nil {
		t.Fatal(err)
	}
	if raw.BasicOpen() || string(raw.AtomID()) != "Legacy&#49;" || string(raw.AddressURI()) != "sip:first@example.test" {
		t.Fatalf("first record = id %q, uri %q, open %t", raw.AtomID(), raw.AddressURI(), raw.BasicOpen())
	}
	owned, entries, err := DecodeXPIDF(wire)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Open || entries[0].ID != "" || entries[0].Tuple != nil ||
		entries[0].Contact != "sip:alice@example.test;method=SUBSCRIBE?subject=one&priority=urgent" {
		t.Fatalf("typed record = %+v", entries)
	}
	offset := bytes.Index(wire, []byte("sip:first@"))
	wire[offset+4] = 'F'
	if string(raw.AddressURI()) != "sip:First@example.test" || string(owned.AddressURI()) != "sip:first@example.test" {
		t.Fatalf("raw and owned URI lifetimes: raw=%q owned=%q", raw.AddressURI(), owned.AddressURI())
	}
	clear(wire)
	out := bytes.Repeat([]byte{0xbd}, len(input)+100)
	n, err := owned.MarshalTo(out)
	if err != nil || out[n] != 0xbd || !bytes.HasPrefix(out[:n], []byte("<?xml ")) {
		t.Fatalf("owned marshal count = %d, error = %v", n, err)
	}
	for _, want := range []string{"Legacy&#49;", "sip:later@example.test", "sip:second@example.test", "one&amp;priority"} {
		if !bytes.Contains(out[:n], []byte(want)) {
			t.Fatalf("serialize lost %q in %s", want, out[:n])
		}
	}
	if n, err := owned.MarshalTo(out[:n-1]); n != 0 || !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("short destination = %d, %v", n, err)
	}
}

func TestXPIDFRejectsUnsupportedInitialRecord(t *testing.T) {
	const presentity = `<presentity uri="sip:alice@example.test"/>`
	const status = `<status status="open"/>`
	const address = `<address uri="sip:desk@example.test">` + status + `</address>`
	const atom = `<atom atomid="desk">` + address + `</atom>`
	for _, input := range []string{
		"",
		"<presence>" + presentity + atom,
		"<presence>" + presentity + atom + "</Presence>",
		`<other>` + presentity + atom + `</other>`,
		`<presence xmlns="urn:unrelated">` + presentity + atom + `</presence>`,
		`<!DOCTYPE presence SYSTEM "urn:fixture:dtd"><presence>` + presentity + atom + `</presence>`,
		`<presence><presentity/>` + presentity + atom + `</presence>`,
		`<presence>` + presentity + `<atom>` + address + `</atom>` + atom + `</presence>`,
		`<presence>` + presentity + `<atom id="first"><address>` + status + `</address>` + address + `</atom></presence>`,
		`<presence>` + presentity + strings.Replace(atom, `status="open"`, `status="unknown"`, 1) + `</presence>`,
	} {
		raw, err := ParseXPIDF([]byte(input))
		if raw != nil || !errors.Is(err, ErrInvalidXPIDF) {
			t.Fatalf("invalid input %q: doc=%v, error=%v", input, raw, err)
		}
		doc, entries, err := DecodeXPIDF([]byte(input))
		if doc != nil || entries != nil || !errors.Is(err, ErrInvalidXPIDF) {
			t.Fatalf("invalid projection %q: doc=%v, entries=%+v, error=%v", input, doc, entries, err)
		}
	}
}

func TestXPIDFBodyUsesOnlyFirstBasicAvailability(t *testing.T) {
	const entity = "sip:alice@example.test"
	type fixture struct {
		entries []TupleStatus
		open    bool
	}
	cases := []fixture{
		{},
		{entries: []TupleStatus{{
			ID: "different-id", Contact: "sip:other@example.test",
			Rich: RichPresence{ID: "rich-only", Activity: ActivityBusy, Note: "rich note"},
		}, {Open: true}}},
		{entries: []TupleStatus{{Open: true, Contact: "sip:other@example.test"}, {ID: "another-id"}}, open: true},
	}
	for _, tt := range cases {
		body, err := BuildXPIDF(entity, tt.entries)
		if err != nil {
			t.Fatal(err)
		}
		media := body.MediaType()
		if string(media.Type)+"/"+string(media.Subtype) != XPIDFMediaType {
			t.Fatalf("unexpected media type %+v", media)
		}
		wire := body.Bytes()
		doc, entries, err := DecodeXPIDF(wire)
		if err != nil || len(entries) != 1 || doc.BasicOpen() != tt.open ||
			entries[0].Open != tt.open || entries[0].Contact != entity+";method=SUBSCRIBE" ||
			entries[0].Rich != (RichPresence{}) || string(doc.AddressURI()) != entity {
			t.Fatalf("body projection %q: entries=%+v, doc=%v, err=%v", wire, entries, doc, err)
		}
		if len(doc.Root().Children()) != 2 || bytes.Contains(wire, []byte("other@example.test")) ||
			bytes.Contains(wire, []byte("different-id")) || bytes.Contains(wire, []byte("rich-only")) ||
			bytes.Contains(wire, []byte("rich note")) || bytes.Contains(wire, []byte("timestamp")) {
			t.Fatalf("typed fields leaked into XPIDF body: %q", wire)
		}
	}
}

func TestXPIDFEditedTreeRetainsSharedElementBound(t *testing.T) {
	doc, err := NewXPIDF("sip:alice@example.test")
	if err != nil {
		t.Fatal(err)
	}
	for range xmltree.MaxInputElements {
		note := &xmltree.Element{Name: []byte("note")}
		if err := doc.Root().AppendChild(note); err != nil {
			t.Fatal(err)
		}
	}
	dst := bytes.Repeat([]byte{0xbd}, xmltree.MaxInputBytes)
	n, err := doc.MarshalTo(dst)
	if n != 0 || !errors.Is(err, ErrInvalidXPIDF) || !errors.Is(err, xmltree.ErrLimit) || dst[0] != 0xbd {
		t.Fatalf("overbound edited XPIDF tree result = %d, %v", n, err)
	}
}
