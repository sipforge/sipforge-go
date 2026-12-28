package presence_test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/presence"
	"github.com/sipforge/sipforge-go/xmltree"
)

const (
	pidfWireNamespace = "urn:ietf:params:xml:ns:pidf"
	pidfXMLNamespace  = "http://www.w3.org/XML/1998/namespace"
	pidfModelSpace    = "urn:ietf:params:xml:ns:pidf:data-model"
	pidfTestEntity    = "pres:alice@example.test"
)

type pidfWireElement struct {
	XMLName  xml.Name
	Attrs    []xml.Attr        `xml:",any,attr"`
	Text     string            `xml:",chardata"`
	Children []pidfWireElement `xml:",any"`
}

func decodePIDFWire(t *testing.T, data []byte) pidfWireElement {
	t.Helper()
	var root pidfWireElement
	if err := xml.Unmarshal(data, &root); err != nil {
		t.Fatalf("standard XML decoder rejected PIDF: %v\n%s", err, data)
	}
	if root.XMLName != (xml.Name{Space: pidfWireNamespace, Local: "presence"}) {
		t.Fatalf("presence root = %+v", root.XMLName)
	}
	return root
}

func pidfWireAttr(element pidfWireElement, space, local string) string {
	for _, a := range element.Attrs {
		if a.Name == (xml.Name{Space: space, Local: local}) {
			return a.Value
		}
	}
	return ""
}

func pidfWireChild(element pidfWireElement, space, local string) *pidfWireElement {
	for i := range element.Children {
		if element.Children[i].XMLName == (xml.Name{Space: space, Local: local}) {
			return &element.Children[i]
		}
	}
	return nil
}

func requirePIDFChildren(t *testing.T, element pidfWireElement, want ...xml.Name) {
	t.Helper()
	var got []xml.Name
	for _, child := range element.Children {
		got = append(got, child.XMLName)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s child order = %+v, want %+v", element.XMLName.Local, got, want)
	}
}

func pidfName(local string) xml.Name {
	return xml.Name{Space: pidfWireNamespace, Local: local}
}

func marshalPIDF(t *testing.T, doc *presence.PIDFDocument) []byte {
	t.Helper()
	buffer := bytes.Repeat([]byte{0xcc}, 8192)
	n, err := doc.MarshalTo(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if n <= 0 || n >= len(buffer) || buffer[n] != 0xcc {
		t.Fatalf("serialized length %d does not protect output guard", n)
	}
	result := buffer[:n:n]
	if !bytes.HasPrefix(result, []byte(`<?xml version="1.0" encoding="UTF-8"?>`)) {
		t.Fatalf("missing UTF-8 declaration: %q", result)
	}
	return result
}

func TestPIDFRecognizesEquivalentNamespaceBindingsAndShadowedExtensions(t *testing.T) {
	const foreign = "urn:example:test:presence"
	for _, prefix := range []string{"", "p:"} {
		t.Run(fmt.Sprintf("prefix=%q", prefix), func(t *testing.T) {
			binding := `xmlns="` + pidfWireNamespace + `"`
			if prefix != "" {
				binding = `xmlns:p="` + pidfWireNamespace + `"`
			}
			fixture := fmt.Sprintf(`<%[1]spresence %[2]s xmlns:x="%[3]s" entity="%[4]s">
  <%[1]stuple id="Visible">
    <%[1]sstatus><%[1]sbasic>open</%[1]sbasic></%[1]sstatus>
    <x:contact>sip:shadow@example.test</x:contact>
    <%[1]scontact priority="0.125">sip:desk@example.test</%[1]scontact>
    <%[1]snote xml:lang="fr">tuple</%[1]snote>
    <%[1]stimestamp>2026-01-02T03:04:05.250+02:00</%[1]stimestamp>
  </%[1]stuple>
  <%[1]snote xml:lang="en">root</%[1]snote>
  <%[1]stuple %[5]s id="Shadow">
    <%[1]sstatus><%[1]sbasic>closed</%[1]sbasic></%[1]sstatus>
  </%[1]stuple>
</%[1]spresence>`,
				prefix, binding, foreign, pidfTestEntity, strings.Replace(binding, pidfWireNamespace, foreign, 1))
			doc, entries, err := presence.DecodePIDF([]byte(fixture))
			if err != nil {
				t.Fatal(err)
			}
			if got := string(doc.Entity()); got != pidfTestEntity {
				t.Fatalf("presentity = %q", got)
			}
			if len(entries) != 1 || entries[0].ID != "Visible" || !entries[0].Open || entries[0].Contact != "sip:desk@example.test" ||
				entries[0].Tuple == nil || doc.FindTuple("Shadow") != nil {
				t.Fatalf("typed projection included a shadowed name or lost real values: %+v", entries)
			}
			tuple := entries[0].Tuple
			if got := string(tuple.Priority()); got != "0.125" {
				t.Fatalf("priority lost lexical spelling: %q", got)
			}
			if got := string(tuple.Timestamp()); got != "2026-01-02T03:04:05.250+02:00" {
				t.Fatalf("timestamp lost lexical spelling: %q", got)
			}
			rootNotes, tupleNotes := doc.Notes(), tuple.Notes()
			if len(rootNotes) != 1 || string(rootNotes[0].Content) != "root" ||
				len(tupleNotes) != 1 || string(tupleNotes[0].Content) != "tuple" {
				t.Fatalf("root and tuple notes mixed: root=%+v tuple=%+v", rootNotes, tupleNotes)
			}
			wire := decodePIDFWire(t, marshalPIDF(t, doc))
			requirePIDFChildren(t, wire, pidfName("tuple"), pidfName("note"), xml.Name{Space: foreign, Local: "tuple"})
			real := wire.Children[0]
			requirePIDFChildren(t, real, pidfName("status"), xml.Name{Space: foreign, Local: "contact"},
				pidfName("contact"), pidfName("note"), pidfName("timestamp"))
			if got, want := pidfWireAttr(real.Children[3], pidfXMLNamespace, "lang"), "fr"; got != want {
				t.Fatalf("tuple xml:lang = %q want %q", got, want)
			}
			if got, want := pidfWireAttr(wire.Children[1], pidfXMLNamespace, "lang"), "en"; got != want {
				t.Fatalf("root xml:lang = %q want %q", got, want)
			}
		})
	}
}

func TestPIDFRejectsInvalidRootsAndCaseMismatchedClosingName(t *testing.T) {
	const fields = ` xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:alice@example.test"`
	for _, tc := range []struct {
		name, input string
	}{
		{name: "zero bytes"},
		{name: "unclosed", input: "<presence" + fields + ">"},
		{name: "case-mismatched closing name", input: "<presence" + fields + "></Presence>"},
		{name: "case-variant root", input: "<Presence" + fields + "/>"},
		{name: "unrelated name", input: "<empty" + fields + "/>"},
		{name: "namespace omitted", input: `<presence entity="pres:alice@example.test"/>`},
		{name: "different namespace", input: `<presence xmlns="urn:example:pidf" entity="pres:alice@example.test"/>`},
		{name: "namespace with suffix", input: `<presence xmlns="urn:ietf:params:xml:ns:pidf:" entity="pres:alice@example.test"/>`},
		{name: "terminator inside counted span", input: "<presence" + fields + "/>\x00"},
		{name: "missing basic or extension status", input: "<presence" + fields + `><tuple id="A"><status/></tuple></presence>`},
		{name: "case-variant basic value", input: "<presence" + fields + `><tuple id="A"><status><basic>Open</basic></status></tuple></presence>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := presence.ParsePIDF([]byte(tc.input))
			if !errors.Is(err, presence.ErrInvalidPIDF) || raw != nil {
				t.Fatalf("ParsePIDF invalid input: doc=%v err=%v", raw, err)
			}
			doc, typed, err := presence.DecodePIDF([]byte(tc.input))
			if !errors.Is(err, presence.ErrInvalidPIDF) || doc != nil || typed != nil {
				t.Fatalf("DecodePIDF invalid input: doc=%v typed=%v err=%v", doc, typed, err)
			}
		})
	}
	doc, typed, err := presence.DecodePIDF([]byte("<presence" + fields + "/>"))
	if err != nil || doc == nil || len(typed) != 0 || len(doc.Tuples()) != 0 {
		t.Fatalf("valid empty presence: doc=%v typed=%v err=%v", doc, typed, err)
	}
}

func TestPIDFCountedSerializationPreservesLexicalReferencesAndBorrowing(t *testing.T) {
	const fixture = `<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:alice@example.test"><tuple id="old"><status><basic>open</basic></status><contact>sip:desk@example.test?subject=info&amp;priority=urgent</contact></tuple><note xml:lang="en">rock &amp; roll &#xE9;</note></presence>`
	backing := append([]byte(fixture), 0, 'X')
	input := backing[:len(fixture)]
	raw, err := presence.ParsePIDF(input)
	if err != nil {
		t.Fatal(err)
	}
	clone := raw.Clone()
	id := bytes.Index(input, []byte(`id="old"`)) + len(`id="`)
	copy(input[id:], "new")
	if tuple := raw.FindTuple("new"); tuple == nil || raw.FindTuple("old") != nil {
		t.Fatal("parsed document did not borrow its valid live input span")
	}
	if tuple := clone.FindTuple("old"); tuple == nil || clone.FindTuple("new") != nil {
		t.Fatal("cloned document borrowed its source input")
	}

	wire := marshalPIDF(t, raw)
	for _, text := range []string{"info&amp;priority=urgent", "rock &amp; roll &#xE9;"} {
		if !bytes.Contains(wire, []byte(text)) {
			t.Fatalf("serialized PIDF changed reference spelling %q: %q", text, wire)
		}
	}
	guarded := bytes.Repeat([]byte{0x9d}, len(wire)+3)
	n, err := raw.MarshalTo(guarded[1 : len(wire)+1 : len(wire)+1])
	if err != nil || n != len(wire) || !bytes.Equal(guarded[1:1+n], wire) ||
		guarded[0] != 0x9d || guarded[len(wire)+1] != 0x9d {
		t.Fatalf("exact-length marshal n=%d err=%v bytes=%q", n, err, guarded)
	}
	short := bytes.Repeat([]byte{0x9d}, len(wire))
	n, err = raw.MarshalTo(short[: len(short)-1 : len(short)-1])
	if n != 0 || !errors.Is(err, io.ErrShortBuffer) || short[len(short)-1] != 0x9d {
		t.Fatalf("short destination n=%d err=%v guard=%x", n, err, short[len(short)-1])
	}
	if backing[len(input)] != 0 || backing[len(input)+1] != 'X' {
		t.Fatalf("counted input guard changed: %q", backing[len(input):])
	}
}

func TestPIDFRawTupleEditingRetainsWireOrder(t *testing.T) {
	doc, err := presence.NewPIDF(pidfTestEntity)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Tuples()) != 0 {
		t.Fatal("new PIDF contains tuples")
	}
	namespace, err := xmltree.NewAttribute([]byte("xmlns:dm"), []byte(pidfModelSpace))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Root().AppendAttribute(namespace); err != nil {
		t.Fatal(err)
	}
	person, err := xmltree.NewElement([]byte("dm:person"))
	if err != nil {
		t.Fatal(err)
	}
	personID, err := xmltree.NewAttribute([]byte("id"), []byte("Person"))
	if err != nil {
		t.Fatal(err)
	}
	if err := person.AppendAttribute(personID); err != nil {
		t.Fatal(err)
	}
	if err := doc.Root().AppendChild(person); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.AddNote("Root & <availability> — café", "fr-CA"); err != nil {
		t.Fatal(err)
	}
	a, err := doc.AddTuple("A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := doc.AddTuple("B")
	if err != nil {
		t.Fatal(err)
	}
	tuples := doc.Tuples()
	if len(tuples) != 2 || tuples[0].Element() != a.Element() || tuples[1].Element() != b.Element() {
		t.Fatalf("tuple traversal lost insertion order: %+v", tuples)
	}
	if err := b.SetID("C"); err != nil {
		t.Fatal(err)
	}
	c := doc.FindTuple("C")
	if !doc.RemoveTuple(a) || doc.FindTuple("A") != nil || doc.FindTuple("B") != nil ||
		c == nil || c.Element() != b.Element() || len(doc.Tuples()) != 1 {
		t.Fatalf("rename/remove left stale tuple identities: %+v", doc.Tuples())
	}
	if open, present := c.Basic(); open || !present {
		t.Fatalf("tuple did not start with a closed basic status: open=%t present=%t", open, present)
	}
	if len(c.Contact()) != 0 || len(c.Priority()) != 0 || len(c.Timestamp()) != 0 {
		t.Fatalf("missing optional fields have values: %q, %q, %q", c.Contact(), c.Priority(), c.Timestamp())
	}
	extension, err := xmltree.NewElement([]byte("dm:deviceID"))
	if err != nil {
		t.Fatal(err)
	}
	extension.Content = []byte("desk")
	if err := c.Element().AppendChild(extension); err != nil {
		t.Fatal(err)
	}

	// Deliberately set the timestamp and note before the contact. Wire
	// order follows the PIDF schema, independently of setter order.
	if err := c.SetTimestamp([]byte("2026-01-02T03:04:05Z")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AddNote("Tuple > root", "en"); err != nil {
		t.Fatal(err)
	}
	contact, priority := []byte("sip:desk@example.test"), []byte("0.125")
	if err := c.SetContact(contact); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPriority(priority); err != nil {
		t.Fatal(err)
	}
	if err := c.SetBasic(true); err != nil {
		t.Fatal(err)
	}
	clear(contact)
	clear(priority)
	if got, want := string(c.Contact()), "sip:desk@example.test"; got != want || string(c.Priority()) != "0.125" {
		t.Fatalf("contact or priority setters borrowed the caller's storage: contact=%q priority=%q", got, c.Priority())
	}

	wire := decodePIDFWire(t, marshalPIDF(t, doc))
	requirePIDFChildren(t, wire, pidfName("tuple"), pidfName("note"), xml.Name{Space: pidfModelSpace, Local: "person"})
	tuple := wire.Children[0]
	requirePIDFChildren(t, tuple, pidfName("status"), xml.Name{Space: pidfModelSpace, Local: "deviceID"},
		pidfName("contact"), pidfName("note"), pidfName("timestamp"))
	requirePIDFChildren(t, tuple.Children[0], pidfName("basic"))
	if pidfWireAttr(tuple, "", "id") != "C" || tuple.Children[0].Children[0].Text != "open" ||
		tuple.Children[2].Text != "sip:desk@example.test" || pidfWireAttr(tuple.Children[2], "", "priority") != "0.125" ||
		tuple.Children[3].Text != "Tuple > root" || tuple.Children[4].Text != "2026-01-02T03:04:05Z" ||
		wire.Children[1].Text != "Root & <availability> — café" || pidfWireAttr(wire.Children[1], pidfXMLNamespace, "lang") != "fr-CA" {
		t.Fatalf("serialized tuple or note differs from caller-supplied values: %+v", wire)
	}
}

func TestPIDFTimestampCopyAndBorrowHaveIndependentOwnership(t *testing.T) {
	doc, err := presence.NewPIDF(pidfTestEntity)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := doc.AddTuple("copy")
	if err != nil {
		t.Fatal(err)
	}
	borrowed, err := doc.AddTuple("borrow")
	if err != nil {
		t.Fatal(err)
	}
	const original = "2026-01-02T03:04:05.250+02:00"
	const replaced = "2026-01-02T03:04:59.250+02:00"
	if err := borrowed.SetBorrowedTimestamp([]byte(original)); err == nil {
		t.Fatal("borrowed timestamp operation created an absent field")
	}
	span := []byte(original)
	if err := copied.SetTimestamp(span); err != nil {
		t.Fatal(err)
	}
	if err := borrowed.SetTimestamp([]byte(original)); err != nil {
		t.Fatal(err)
	}
	if err := borrowed.SetBorrowedTimestamp(span); err != nil {
		t.Fatal(err)
	}
	frozen := doc.Clone()
	copy(span, replaced)
	if got := string(copied.Timestamp()); got != original {
		t.Fatalf("copying timestamp followed caller edits: %q", got)
	}
	if got := string(borrowed.Timestamp()); got != replaced {
		t.Fatalf("borrowing timestamp did not follow caller edits: %q", got)
	}
	if got := string(frozen.FindTuple("borrow").Timestamp()); got != original {
		t.Fatalf("cloned timestamp followed caller edits: %q", got)
	}
	wire := decodePIDFWire(t, marshalPIDF(t, doc))
	for index, want := range []string{original, replaced} {
		got := pidfWireChild(wire.Children[index], pidfWireNamespace, "timestamp")
		if got == nil || got.Text != want {
			t.Fatalf("wire timestamp %d = %+v want=%q", index, got, want)
		}
	}
}

func TestPIDFOwnedProjectionKeepsFirstEightAndExtensionOnlyStatus(t *testing.T) {
	const foreign = "urn:example:test:extension-status"
	var fixture strings.Builder
	fmt.Fprintf(&fixture, `<presence xmlns="%s" xmlns:ex="%s" entity="%s">`, pidfWireNamespace, foreign, pidfTestEntity)
	fixture.WriteString(`<tuple id="tuple-1"><status><basic xmlns="urn:example:test:extension-status">open</basic><ex:state>away</ex:state></status></tuple>`)
	fixture.WriteString(`<tuple id="tuple-&#x32;"><status><basic>open</basic></status><contact>sip:desk@example.test?subject=info&amp;priority=urgent</contact></tuple>`)
	for i := 3; i <= 9; i++ {
		fmt.Fprintf(&fixture, `<tuple id="tuple-%d"><status><basic>closed</basic></status></tuple>`, i)
	}
	fixture.WriteString("</presence>")
	input := []byte(fixture.String())
	doc, entries, err := presence.DecodePIDF(input)
	if err != nil {
		t.Fatal(err)
	}
	raw := doc.Tuples()
	if len(raw) != 9 || len(entries) != 8 || string(raw[8].ID()) != "tuple-9" {
		t.Fatalf("typed or raw traversal length: typed=%d raw=%d", len(entries), len(raw))
	}
	for i, entry := range entries {
		if entry.ID != fmt.Sprintf("tuple-%d", i+1) || entry.Open != (i == 1) ||
			entry.Tuple == nil || entry.Tuple.Element() != raw[i].Element() {
			t.Fatalf("entry %d does not project its own tuple: %+v", i, entry)
		}
	}
	if open, present := entries[0].Tuple.Basic(); open || present || entries[0].Contact != "" {
		t.Fatalf("foreign-only status became typed basic: open=%t present=%t contact=%q", open, present, entries[0].Contact)
	}
	const lexical = "sip:desk@example.test?subject=info&amp;priority=urgent"
	const semantic = "sip:desk@example.test?subject=info&priority=urgent"
	clear(input)
	if entries[1].Contact != semantic || string(entries[1].Tuple.Contact()) != lexical ||
		string(entries[1].Tuple.ID()) != "tuple-&#x32;" || string(doc.Entity()) != pidfTestEntity {
		t.Fatalf("owned PIDF projection lost lexical or interpreted values: %+v contact=%q id=%q",
			entries[1], entries[1].Tuple.Contact(), entries[1].Tuple.ID())
	}
	wire := decodePIDFWire(t, marshalPIDF(t, doc))
	status := wire.Children[0].Children[0]
	requirePIDFChildren(t, status, xml.Name{Space: foreign, Local: "basic"}, xml.Name{Space: foreign, Local: "state"})
	if err := entries[0].Tuple.SetBasic(false); err != nil {
		t.Fatal(err)
	}
	wire = decodePIDFWire(t, marshalPIDF(t, doc))
	requirePIDFChildren(t, wire.Children[0].Children[0], pidfName("basic"), xml.Name{Space: foreign, Local: "basic"}, xml.Name{Space: foreign, Local: "state"})
}

func TestPIDFBuildsCompleteTypedDocumentsWithIndependentGenerationTimes(t *testing.T) {
	entries := []presence.TupleStatus{
		{ID: "Δelta-初", Open: true, Contact: "sip:desk@example.test?subject=info&priority=urgent"},
		{Open: false},
		{Open: true},
	}
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("east", 2*60*60))
	for _, instant := range []time.Time{base, base.Add(time.Nanosecond).In(time.FixedZone("west", -4*60*60))} {
		calls := 0
		source := slices.Clone(entries)
		body, err := presence.BuildPIDF(pidfTestEntity, source, presence.PIDFBodyOptions{Now: func() time.Time {
			calls++
			return instant.Add(time.Duration(calls-1) * time.Second)
		}})
		if err != nil {
			t.Fatal(err)
		}
		clear(source)
		if media := body.MediaType(); string(media.Type)+"/"+string(media.Subtype) != "application/pidf+xml" || calls != 1 {
			t.Fatalf("typed body media=%+v clock sampled %d times", media, calls)
		}
		root := decodePIDFWire(t, body.Bytes())
		if len(root.Children) != len(entries) || pidfWireAttr(root, "", "entity") != pidfTestEntity {
			t.Fatalf("typed body lost entity or tuples: %+v", root)
		}
		ids := make(map[string]bool)
		for index, tuple := range root.Children {
			id := pidfWireAttr(tuple, "", "id")
			if tuple.XMLName != pidfName("tuple") || id == "" || ids[id] || entries[index].ID != "" && entries[index].ID != id {
				t.Fatalf("tuple %d has invalid, colliding or changed ID %q", index, id)
			}
			ids[id] = true
			basic := pidfWireChild(tuple.Children[0], pidfWireNamespace, "basic")
			want := "closed"
			if entries[index].Open {
				want = "open"
			}
			if basic == nil || basic.Text != want {
				t.Fatalf("tuple %d basic=%+v want=%q", index, basic, want)
			}
			contact := pidfWireChild(tuple, pidfWireNamespace, "contact")
			if entries[index].Contact != "" && (contact == nil || contact.Text != entries[index].Contact) ||
				entries[index].Contact == "" && contact != nil {
				t.Fatalf("tuple %d contact=%+v want=%q", index, contact, entries[index].Contact)
			}
			stamp := pidfWireChild(tuple, pidfWireNamespace, "timestamp")
			if stamp == nil || stamp.Text != instant.UTC().Format(time.RFC3339Nano) {
				t.Fatalf("tuple %d timestamp=%+v want UTC %v", index, stamp, instant.UTC())
			}
		}
	}

	empty, err := presence.BuildPIDF(pidfTestEntity, nil, presence.PIDFBodyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc := decodePIDFWire(t, empty.Bytes()); len(doc.Children) != 0 || pidfWireAttr(doc, "", "entity") != pidfTestEntity {
		t.Fatalf("empty typed status lost root or gained tuples: %+v", doc)
	}
}

func TestPIDFBuildCanDisableAutomaticTimestampsWithoutRemovingRawSetter(t *testing.T) {
	entry := presence.TupleStatus{ID: "selected", Open: true}
	calls := 0
	body, err := presence.BuildPIDF(pidfTestEntity, []presence.TupleStatus{entry}, presence.PIDFBodyOptions{
		DisableTimestamps: true,
		Now: func() time.Time {
			calls++
			return time.Time{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	wire := decodePIDFWire(t, body.Bytes())
	if len(wire.Children) != 1 || pidfWireChild(wire.Children[0], pidfWireNamespace, "timestamp") != nil || calls != 0 {
		t.Fatalf("timestamp opt-out generated timestamp or called its clock: %+v calls=%d", wire, calls)
	}
	doc, err := presence.ParsePIDF(body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	tuple := doc.FindTuple("selected")
	if tuple == nil {
		t.Fatal("timestamp opt-out body did not preserve its selected tuple")
	}
	if err := tuple.SetTimestamp([]byte("2026-02-01T04:05:06Z")); err != nil {
		t.Fatal(err)
	}
	wire = decodePIDFWire(t, marshalPIDF(t, doc))
	if got := pidfWireChild(wire.Children[0], pidfWireNamespace, "timestamp"); got == nil || got.Text != "2026-02-01T04:05:06Z" {
		t.Fatalf("explicit timestamp after opt-out = %+v", got)
	}
}

func TestPIDFBuilderRejectsInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		name, entity string
		entries      []presence.TupleStatus
	}{
		{name: "presentity is relative", entity: "alice"},
		{name: "duplicate IDs", entity: pidfTestEntity, entries: []presence.TupleStatus{{ID: "same"}, {ID: "same"}}},
		{name: "invalid XML ID", entity: pidfTestEntity, entries: []presence.TupleStatus{{ID: "has space"}}},
		{name: "invalid contact URI", entity: pidfTestEntity, entries: []presence.TupleStatus{{ID: "tuple", Contact: "not a URI"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := presence.BuildPIDF(tc.entity, tc.entries, presence.PIDFBodyOptions{})
			if !errors.Is(err, presence.ErrInvalidPIDF) || body != nil {
				t.Fatalf("invalid PIDF body=%v err=%v", body, err)
			}
		})
	}
}
