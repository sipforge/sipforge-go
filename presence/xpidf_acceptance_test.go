package presence_test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/presence"
)

const xpidfWireMediaType = "application/xpidf+xml"

func marshalXPIDF(t *testing.T, doc *presence.XPIDFDocument) []byte {
	t.Helper()
	buffer := bytes.Repeat([]byte{0xac}, 4096)
	count, err := doc.MarshalTo(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if count <= 0 || count >= len(buffer) || buffer[count] != 0xac {
		t.Fatalf("XPIDF marshal count=%d or output guard changed", count)
	}
	wire := buffer[:count:count]
	if !bytes.HasPrefix(wire, []byte(`<?xml version="1.0" encoding="UTF-8"?>`)) {
		t.Fatalf("missing XPIDF XML declaration: %q", wire)
	}
	return wire
}

func readXPIDFRecord(t *testing.T, wire []byte) (presentity, address, atomID, status string) {
	t.Helper()
	var root pidfWireElement
	if err := xml.Unmarshal(wire, &root); err != nil {
		t.Fatalf("standard XML decoder rejected XPIDF: %v\n%s", err, wire)
	}
	if root.XMLName != (xml.Name{Local: "presence"}) {
		t.Fatalf("XPIDF root = %+v", root.XMLName)
	}
	requirePIDFChildren(t, root, xml.Name{Local: "presentity"}, xml.Name{Local: "atom"})
	atom := root.Children[1]
	requirePIDFChildren(t, atom, xml.Name{Local: "address"})
	addr := atom.Children[0]
	requirePIDFChildren(t, addr, xml.Name{Local: "status"})
	requirePIDFChildren(t, addr.Children[0])
	return pidfWireAttr(root.Children[0], "", "uri"), pidfWireAttr(addr, "", "uri"),
		pidfWireAttr(atom, "", "atomid"), pidfWireAttr(addr.Children[0], "", "status")
}

func TestXPIDFConstructsOpenDocumentAndEditsBothURIs(t *testing.T) {
	for _, test := range []struct {
		name, address, presentity string
	}{
		{
			name:       "sip",
			address:    "sip:alice@example.test",
			presentity: "sip:alice@example.test;method=SUBSCRIBE",
		},
		{
			name:       "sips with parameters and headers",
			address:    "sips:alice@example.test;transport=tcp?subject=info&priority=urgent",
			presentity: "sips:alice@example.test;transport=tcp;method=SUBSCRIBE?subject=info&priority=urgent",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			doc, err := presence.NewXPIDF(test.address)
			if err != nil {
				t.Fatal(err)
			}
			if doc.Root() == nil || !doc.BasicOpen() || len(doc.AtomID()) == 0 {
				t.Fatalf("new XPIDF lacks open root/atom: root=%p atom ID=%q open=%t", doc.Root(), doc.AtomID(), doc.BasicOpen())
			}
			presentity, address, id, status := readXPIDFRecord(t, marshalXPIDF(t, doc))
			if presentity != test.presentity || address != test.address || id != string(doc.AtomID()) || status != "open" {
				t.Fatalf("initial wire fields = %q, %q, %q, %q", presentity, address, id, status)
			}
			editing := doc.Clone()
			const replacement = "sip:desk@example.test?subject=unavailable&priority=normal"
			if err := editing.SetURI(replacement); err != nil {
				t.Fatal(err)
			}
			if err := editing.SetBasic(false); err != nil {
				t.Fatal(err)
			}
			presentity, address, retainedID, status := readXPIDFRecord(t, marshalXPIDF(t, editing))
			if presentity != replacement || address != replacement || retainedID != id || status != "closed" || editing.BasicOpen() {
				t.Fatalf("edited fields = %q, %q, %q, %q", presentity, address, retainedID, status)
			}
			if original, _, _, _ := readXPIDFRecord(t, marshalXPIDF(t, doc)); original != test.presentity || !doc.BasicOpen() {
				t.Fatalf("edits reached original XPIDF: presentity=%q open=%t", original, doc.BasicOpen())
			}
		})
	}
}

func TestXPIDFBuildsOnlyTheFirstAvailability(t *testing.T) {
	const uri = "sip:publisher@example.test"
	if presence.XPIDFMediaType != xpidfWireMediaType {
		t.Fatalf("XPIDF media constant = %q", presence.XPIDFMediaType)
	}
	for _, test := range []struct {
		name    string
		entries []presence.TupleStatus
		want    string
	}{
		{
			name: "first closed ignores other fields",
			entries: []presence.TupleStatus{
				{ID: "supplied-id", Contact: "sip:contact@example.test", Rich: presence.RichPresence{ID: "person-id", Activity: presence.ActivityAway, Note: "personal note"}},
				{ID: "another-id", Contact: "sip:other@example.test", Open: true},
			},
			want: "closed",
		},
		{name: "first open", entries: []presence.TupleStatus{{Open: true}, {}}, want: "open"},
		{name: "empty", want: "closed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, err := presence.BuildXPIDF(uri, test.entries)
			if err != nil {
				t.Fatal(err)
			}
			media := body.MediaType()
			if got := string(media.Type) + "/" + string(media.Subtype); got != xpidfWireMediaType {
				t.Fatalf("body media type = %q", got)
			}
			presentity, address, id, status := readXPIDFRecord(t, body.Bytes())
			if presentity != uri+";method=SUBSCRIBE" || address != uri || id == "" || id == "supplied-id" ||
				id == "another-id" || id == "person-id" || status != test.want {
				t.Fatalf("body fields = %q, %q, %q, %q", presentity, address, id, status)
			}
			if _, entries, err := presence.DecodeXPIDF(body.Bytes()); err != nil || len(entries) != 1 ||
				entries[0].Open != (test.want == "open") || entries[0].Contact != presentity {
				t.Fatalf("generated body decode = %+v, %v", entries, err)
			}
		})
	}
}

func TestXPIDFFirstRecordProjectionAndCountedOwnership(t *testing.T) {
	const presentityRaw = "sip:alice@example.test;method=SUBSCRIBE?subject=&#x41;&amp;priority=urgent"
	const presentityText = "sip:alice@example.test;method=SUBSCRIBE?subject=A&priority=urgent"
	const fixture = `<?xml version="1.0" encoding="UTF-8"?>
<presence>
  <presentity uri="` + presentityRaw + `"/>
  <atom id="first-&#49;">
    <address uri="sip:first@example.test"><status status="inuse"/></address>
    <address uri="sip:second@example.test"><status status="open"/></address>
  </atom>
  <atom atomid="later">
    <address uri="sip:later@example.test"><status status="open"/></address>
  </atom>
</presence>`
	backing := append([]byte(fixture), 0, 'X')
	input := backing[:len(fixture):len(backing)]
	borrowed, err := presence.ParseXPIDF(input)
	if err != nil {
		t.Fatal(err)
	}
	owned, entries, err := presence.DecodeXPIDF(input)
	if err != nil {
		t.Fatal(err)
	}
	clone := borrowed.Clone()
	if len(entries) != 1 || entries[0] != (presence.TupleStatus{Contact: presentityText}) {
		t.Fatalf("typed earliest record = %+v", entries)
	}
	if borrowed.BasicOpen() || string(borrowed.AtomID()) != "first-&#49;" ||
		string(borrowed.AddressURI()) != "sip:first@example.test" || string(borrowed.PresentityURI()) != presentityRaw {
		t.Fatalf("raw earliest record %q %q %q open=%t", borrowed.AtomID(), borrowed.AddressURI(), borrowed.PresentityURI(), borrowed.BasicOpen())
	}
	start := bytes.Index(input, []byte("sip:first@"))
	if start < 0 {
		t.Fatal("fixture address not found")
	}
	copy(input[start:], "sip:other@")
	if string(borrowed.AddressURI()) != "sip:other@example.test" || string(clone.AddressURI()) != "sip:first@example.test" {
		t.Fatalf("borrowed and cloned addresses = %q and %q", borrowed.AddressURI(), clone.AddressURI())
	}
	clear(input)
	if entries[0].Contact != presentityText || string(owned.PresentityURI()) != presentityRaw ||
		string(owned.AtomID()) != "first-&#49;" || string(owned.AddressURI()) != "sip:first@example.test" {
		t.Fatalf("owned fields changed after input reuse: %+v, %q, %q, %q", entries, owned.PresentityURI(), owned.AtomID(), owned.AddressURI())
	}
	wire := marshalXPIDF(t, owned)
	if !bytes.Contains(wire, []byte(presentityRaw)) || !bytes.Contains(wire, []byte("first-&#49;")) {
		t.Fatalf("reference spelling changed: %s", wire)
	}
	guarded := bytes.Repeat([]byte{0xd5}, len(wire)+2)
	if n, err := owned.MarshalTo(guarded[1 : len(guarded)-1]); n != len(wire) || err != nil ||
		!bytes.Equal(guarded[1:len(guarded)-1], wire) || guarded[0] != 0xd5 || guarded[len(guarded)-1] != 0xd5 {
		t.Fatalf("exact-length marshal n=%d err=%v borders=%x,%x", n, err, guarded[0], guarded[len(guarded)-1])
	}
	if _, err := owned.MarshalTo(make([]byte, len(wire)-1)); !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("short marshal err = %v", err)
	}
}

func TestXPIDFReturnsItsOwnParseErrorForIncompleteRecords(t *testing.T) {
	const valid = `<presence><presentity uri="sip:alice@example.test"/><atom atomid="known"><address uri="sip:desk@example.test"><status status="open"/></address></atom></presence>`
	for _, test := range []struct{ name, wire string }{
		{"empty", ""},
		{"malformed", strings.TrimSuffix(valid, "</presence>")},
		{"unsupported doctype", `<!DOCTYPE presence SYSTEM "xpidf.dtd">` + valid},
		{"other root", "<not-presence/>"},
		{"wrong namespace", strings.Replace(valid, "<presence>", `<presence xmlns="urn:example:unrelated">`, 1)},
		{"presentity exists outside direct scope", strings.Replace(valid, `<presentity uri="sip:alice@example.test"/>`, `<ext><presentity uri="sip:alice@example.test"/></ext>`, 1)},
		{"missing presentity URI", strings.Replace(valid, ` uri="sip:alice@example.test"`, "", 1)},
		{"missing atom ID", strings.Replace(valid, ` atomid="known"`, "", 1)},
		{"missing address URI", strings.Replace(valid, ` uri="sip:desk@example.test"`, "", 1)},
		{"missing status value", strings.Replace(valid, ` status="open"`, "", 1)},
		{"invalid first record cannot be skipped", strings.Replace(valid, `<atom atomid="known">`, `<atom atomid="bad"><address uri="sip:missing@example.test"/></atom><atom atomid="known">`, 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if doc, err := presence.ParseXPIDF([]byte(test.wire)); doc != nil || !errors.Is(err, presence.ErrInvalidXPIDF) ||
				errors.Is(err, presence.ErrInvalidPIDF) {
				t.Fatalf("raw parse = %p, %v", doc, err)
			}
			if doc, entries, err := presence.DecodeXPIDF([]byte(test.wire)); doc != nil || entries != nil ||
				!errors.Is(err, presence.ErrInvalidXPIDF) || errors.Is(err, presence.ErrInvalidPIDF) {
				t.Fatalf("typed decode = %p, %+v, %v", doc, entries, err)
			}
		})
	}
}
