package presence_test

import (
	"bytes"
	"encoding/xml"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/presence"
)

const rpidWireNamespace = "urn:ietf:params:xml:ns:pidf:rpid"

func rpidName(local string) xml.Name {
	return xml.Name{Space: rpidWireNamespace, Local: local}
}

func personName() xml.Name {
	return xml.Name{Space: pidfModelSpace, Local: "person"}
}

func assertRich(t *testing.T, doc *presence.PIDFDocument, want presence.RichPresence, present bool) {
	t.Helper()
	got, ok := doc.Rich()
	if got != want || ok != present {
		t.Fatalf("direct rich projection = %+v, %t; want %+v, %t", got, ok, want, present)
	}
}

func TestRPIDBuildUsesFirstTupleRichRecordIndependentlyOfBasicStatus(t *testing.T) {
	const note = "Busy & <wrapping up> — déjà"
	first := presence.RichPresence{ID: "PersonOne", Activity: presence.ActivityBusy, Note: note}
	second := presence.RichPresence{ID: "PersonTwo", Activity: presence.ActivityAway, Note: "Discard this second tuple's rich record"}
	status := []presence.TupleStatus{
		{ID: "Desk", Open: true, Contact: "sip:desk@example.test", Rich: first},
		{ID: "Phone", Rich: second},
	}
	body, err := presence.BuildPIDF(pidfTestEntity, status, presence.PIDFBodyOptions{DisableTimestamps: true})
	if err != nil {
		t.Fatal(err)
	}
	raw := body.Bytes()
	if !bytes.Contains(raw, []byte("Busy &amp; &lt;wrapping up&gt;")) {
		t.Fatalf("typed person note was not escaped: %s", raw)
	}
	root := decodePIDFWire(t, raw)
	requirePIDFChildren(t, root, pidfName("tuple"), pidfName("tuple"), personName())
	person := root.Children[2]
	if actual := pidfWireAttr(person, "", "id"); actual != first.ID {
		t.Fatalf("person ID = %q", actual)
	}
	requirePIDFChildren(t, person, rpidName("activities"), xml.Name{Space: pidfModelSpace, Local: "note"})
	requirePIDFChildren(t, person.Children[0], rpidName("busy"))
	personNote := person.Children[1]
	tupleNote := pidfWireChild(root.Children[0], pidfWireNamespace, "note")
	if personNote.Text != note || tupleNote == nil || tupleNote.Text != note ||
		pidfWireChild(root.Children[1], pidfWireNamespace, "note") != nil {
		t.Fatalf("rich note compatibility placement: person=%q tuple=%+v", personNote.Text, tupleNote)
	}
	doc, got, err := presence.DecodePIDF(raw)
	if err != nil {
		t.Fatal(err)
	}
	assertRich(t, doc, first, true)
	if len(got) != 2 || got[0].ID != "Desk" || !got[0].Open || got[0].Rich != first ||
		got[1].ID != "Phone" || got[1].Open || got[1].Rich != (presence.RichPresence{}) {
		t.Fatalf("decoded typed entries = %+v", got)
	}
	if len(doc.Tuples()[0].Notes()) != 1 || !bytes.Contains(doc.Tuples()[0].Notes()[0].Content, []byte("&amp; &lt;")) {
		t.Fatalf("raw lexical tuple note changed: %+v", doc.Tuples()[0].Notes())
	}

	body, err = presence.BuildPIDF(pidfTestEntity, []presence.TupleStatus{{ID: "Plain"}, {ID: "Second", Rich: second}},
		presence.PIDFBodyOptions{DisableTimestamps: true})
	if err != nil {
		t.Fatal(err)
	}
	doc, got, err = presence.DecodePIDF(body.Bytes())
	if err != nil || len(got) != 2 {
		t.Fatalf("PIDF with rich fields only on the second input = %+v, %v", got, err)
	}
	assertRich(t, doc, presence.RichPresence{}, false)
}

func TestRPIDRawAddsOrderedDistinctPeopleAndPreservesCompatibilityNotes(t *testing.T) {
	doc, err := presence.NewPIDF(pidfTestEntity)
	if err != nil {
		t.Fatal(err)
	}
	tuple, err := doc.AddTuple("Desk")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tuple.AddNote("existing tuple note", "de"); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.AddNote("existing root note", "en"); err != nil {
		t.Fatal(err)
	}
	first := presence.RichPresence{ID: "First", Activity: presence.ActivityUnknown, Note: "This person's own note"}
	for _, rich := range []presence.RichPresence{first, {Activity: presence.ActivityAway}, {Activity: presence.ActivityBusy}} {
		if err := doc.AddRich(rich); err != nil {
			t.Fatal(err)
		}
	}
	root := decodePIDFWire(t, marshalPIDF(t, doc))
	requirePIDFChildren(t, root, pidfName("tuple"), pidfName("note"), personName(), personName(), personName())
	if root.Children[1].Text != "existing root note" || pidfWireAttr(root.Children[1], pidfXMLNamespace, "lang") != "en" {
		t.Fatalf("root compatibility note changed: %+v", root.Children[1])
	}
	tupleNote := pidfWireChild(root.Children[0], pidfWireNamespace, "note")
	if tupleNote == nil || tupleNote.Text != "existing tuple note" || pidfWireAttr(*tupleNote, pidfXMLNamespace, "lang") != "de" {
		t.Fatalf("tuple compatibility note changed: %+v", tupleNote)
	}
	ids := make(map[string]bool)
	for i, activity := range []string{"unknown", "away", "busy"} {
		person := root.Children[i+2]
		id := pidfWireAttr(person, "", "id")
		if id == "" || ids[id] || i == 0 && id != first.ID {
			t.Fatalf("occurrence %d has missing, duplicated or changed ID %q", i, id)
		}
		ids[id] = true
		activities := pidfWireChild(person, rpidWireNamespace, "activities")
		if activities == nil {
			t.Fatalf("person %q is missing activities", id)
		}
		requirePIDFChildren(t, *activities, rpidName(activity))
		if i == 0 {
			note := pidfWireChild(person, pidfModelSpace, "note")
			if note == nil || note.Text != first.Note {
				t.Fatalf("first person note = %+v", note)
			}
		}
	}
	assertRich(t, doc, first, true)
	before := marshalPIDF(t, doc)
	if err := doc.AddRich(presence.RichPresence{ID: "First", Activity: presence.ActivityBusy}); err == nil {
		t.Fatal("duplicate occurrence ID was accepted")
	}
	if after := marshalPIDF(t, doc); !bytes.Equal(after, before) {
		t.Fatalf("rejected occurrence changed XML: %s", after)
	}
}

func TestRPIDNoteOnlyAndPersonWithNoTuple(t *testing.T) {
	for _, test := range []struct {
		name      string
		rich      presence.RichPresence
		children  []xml.Name
		projected bool
	}{
		{name: "empty"},
		{name: "note only", rich: presence.RichPresence{Note: "Root & family"}, children: []xml.Name{pidfName("note")}, projected: true},
		{name: "person only", rich: presence.RichPresence{ID: "P", Activity: presence.ActivityAway}, children: []xml.Name{personName()}, projected: true},
		{name: "person and root compatibility note", rich: presence.RichPresence{ID: "P", Activity: presence.ActivityBusy, Note: "Line is <busy>"}, children: []xml.Name{pidfName("note"), personName()}, projected: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			doc, err := presence.NewPIDF(pidfTestEntity)
			if err != nil {
				t.Fatal(err)
			}
			if err := doc.AddRich(test.rich); err != nil {
				t.Fatal(err)
			}
			wire := marshalPIDF(t, doc)
			root := decodePIDFWire(t, wire)
			requirePIDFChildren(t, root, test.children...)
			if test.rich.Note != "" && root.Children[0].Text != test.rich.Note {
				t.Fatalf("root compatibility note = %q", root.Children[0].Text)
			}
			parsed, typed, err := presence.DecodePIDF(wire)
			if err != nil || len(typed) != 0 {
				t.Fatalf("person with zero tuples: typed=%+v err=%v", typed, err)
			}
			assertRich(t, parsed, test.rich, test.projected)
		})
	}
}

func TestRPIDDirectProjectionUsesQualifiedFirstPersonAndNotePrecedence(t *testing.T) {
	const fixture = `<p:presence xmlns:p="urn:ietf:params:xml:ns:pidf"
      xmlns:m="urn:ietf:params:xml:ns:pidf:data-model"
      xmlns:act="urn:ietf:params:xml:ns:pidf:rpid"
      xmlns:f="urn:example:foreign" entity="pres:alice@example.test">
  <p:tuple id="tuple"><p:status><p:basic>open</p:basic></p:status><p:note>Tup&#108;e note</p:note></p:tuple>
  <p:note>Root note</p:note>
  <f:person id="Before"><act:activities><act:busy/></act:activities></f:person>
  <m:person id="Pe&#114;son">
    <f:activities><act:busy/></f:activities>
    <act:activities from="2000-01-01T00:00:00Z" until="2000-01-02T00:00:00Z">
      <act:note xml:lang="en">Away &amp; &#x3C;quiet&#62;</act:note>
      <act:note xml:lang="fr">Later activity note</act:note>
      <act:away/><act:busy/>
      <f:note>Ignored note</f:note>
    </act:activities>
    <act:activities><act:busy/></act:activities>
    <m:note xml:lang="it">Person note one</m:note><m:note xml:lang="es">Person note two</m:note>
    <f:opaque f:marker="preserved">x&#x21;</f:opaque>
    <m:timestamp>1999-12-31T23:59:59Z</m:timestamp>
  </m:person>
  <m:person id="Later"><act:activities><act:busy/></act:activities></m:person>
</p:presence>`
	const activityNotes = `<act:note xml:lang="en">Away &amp; &#x3C;quiet&#62;</act:note>
      <act:note xml:lang="fr">Later activity note</act:note>`
	const personNotes = `<m:note xml:lang="it">Person note one</m:note><m:note xml:lang="es">Person note two</m:note>`
	withoutActivity := strings.Replace(fixture, activityNotes, "", 1)
	emptyActivity := strings.Replace(fixture, activityNotes, `<act:note xml:lang="en"/><act:note xml:lang="fr">Nonempty</act:note>`, 1)
	withoutPerson := strings.Replace(withoutActivity, personNotes, "", 1)
	withoutTuple := strings.Replace(withoutPerson, `<p:note>Tup&#108;e note</p:note>`, "", 1)
	for _, test := range []struct{ name, wire, note string }{
		{"activity", fixture, "Away & <quiet>"},
		{"empty first activity note", emptyActivity, ""},
		{"first person", withoutActivity, "Person note one"},
		{"first tuple", withoutPerson, "Tuple note"},
		{"root", withoutTuple, "Root note"},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := []byte(test.wire)
			doc, err := presence.ParsePIDF(input)
			if err != nil {
				t.Fatal(err)
			}
			want := presence.RichPresence{ID: "Person", Activity: presence.ActivityAway, Note: test.note}
			assertRich(t, doc, want, true)
			extracted, _ := doc.Rich()
			wire := marshalPIDF(t, doc)
			root := decodePIDFWire(t, wire)
			person := pidfWireChild(root, pidfModelSpace, "person")
			if person == nil {
				t.Fatal("wire lost qualified person")
			}
			activities := pidfWireChild(*person, rpidWireNamespace, "activities")
			stamp := pidfWireChild(*person, pidfModelSpace, "timestamp")
			foreign := pidfWireChild(*person, "urn:example:foreign", "opaque")
			if activities == nil || pidfWireAttr(*activities, "", "from") != "2000-01-01T00:00:00Z" ||
				pidfWireAttr(*activities, "", "until") != "2000-01-02T00:00:00Z" || stamp == nil || stamp.Text != "1999-12-31T23:59:59Z" ||
				foreign == nil || pidfWireAttr(*foreign, "urn:example:foreign", "marker") != "preserved" || foreign.Text != "x!" ||
				!bytes.Contains(wire, []byte("x&#x21;")) {
				t.Fatalf("rich metadata changed: activities=%+v timestamp=%+v extension=%+v", activities, stamp, foreign)
			}
			clear(input)
			if extracted != want {
				t.Fatalf("extracted rich text aliased raw input: %+v", extracted)
			}
			if _, typed, err := presence.DecodePIDF(wire); err != nil || len(typed) != 1 || typed[0].Rich != want ||
				!typed[0].Open {
				t.Fatalf("owned typed rich projection = %+v, %v", typed, err)
			}
		})
	}
}

func TestRPIDTypedRichNotePreservesLeadingSpaces(t *testing.T) {
	for _, note := range []string{"  leading spaces", "   "} {
		t.Run(note, func(t *testing.T) {
			rich := presence.RichPresence{ID: "Person", Activity: presence.ActivityBusy, Note: note}
			body, err := presence.BuildPIDF(pidfTestEntity, []presence.TupleStatus{{ID: "Desk", Rich: rich}},
				presence.PIDFBodyOptions{DisableTimestamps: true})
			if err != nil {
				t.Fatal(err)
			}
			wire := decodePIDFWire(t, body.Bytes())
			person := pidfWireChild(wire, pidfModelSpace, "person")
			tuple := pidfWireChild(wire, pidfWireNamespace, "tuple")
			if person == nil || tuple == nil {
				t.Fatalf("missing person or tuple: person=%+v tuple=%+v", person, tuple)
			}
			personNote := pidfWireChild(*person, pidfModelSpace, "note")
			tupleNote := pidfWireChild(*tuple, pidfWireNamespace, "note")
			if personNote == nil || personNote.Text != note || tupleNote == nil || tupleNote.Text != note {
				t.Fatalf("space in typed note lost on the wire: person=%+v tuple=%+v", personNote, tupleNote)
			}
			doc, typed, err := presence.DecodePIDF(body.Bytes())
			if err != nil || len(typed) != 1 || typed[0].Rich != rich {
				t.Fatalf("space in typed note lost during decode: typed=%+v err=%v", typed, err)
			}
			assertRich(t, doc, rich, true)
		})
	}
}

func TestRPIDProjectsUnknownForUnrepresentableFirstActivity(t *testing.T) {
	const header = `<p:presence xmlns:p="urn:ietf:params:xml:ns:pidf"
      xmlns:m="urn:ietf:params:xml:ns:pidf:data-model" xmlns:r="urn:ietf:params:xml:ns:pidf:rpid"
      xmlns:f="urn:example:foreign" entity="pres:alice@example.test">
      <m:person id="Person">`
	const footer = `</m:person></p:presence>`
	for _, test := range []struct{ name, activities string }{
		{"missing", ""},
		{"explicit unknown", `<r:activities><r:unknown/><r:busy/></r:activities>`},
		{"first activity not supported", `<r:activities><r:meeting/><r:busy/></r:activities>`},
		{"first activity in different namespace", `<r:activities><f:away/><r:busy/></r:activities>`},
		{"first activities block empty", `<r:activities/><r:activities><r:busy/></r:activities>`},
		{"namespace shadowing", `<r:activities xmlns:r="urn:example:foreign"><r:away/></r:activities>`},
	} {
		t.Run(test.name, func(t *testing.T) {
			doc, err := presence.ParsePIDF([]byte(header + test.activities + footer))
			if err != nil {
				t.Fatal(err)
			}
			assertRich(t, doc, presence.RichPresence{ID: "Person", Activity: presence.ActivityUnknown}, true)
		})
	}
}
