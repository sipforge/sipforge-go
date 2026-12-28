package dialogevent_test

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/dialogevent"
	"github.com/sipforge/sipforge-go/xmltree"
)

const dialogInfoNS = "urn:ietf:params:xml:ns:dialog-info"
const dialogInfoMedia = "application/dialog-info+xml"
const dialogInfoEntity = "sip:alice@example.test"

func documentXML(entity, version, state, children string) string {
	return fmt.Sprintf(`<dialog-info xmlns="%s" entity="%s" version="%s" state="%s">%s</dialog-info>`,
		dialogInfoNS, entity, version, state, children)
}

func dialogXML(id, state string) string {
	return fmt.Sprintf(`<dialog id="%s"><state>%s</state></dialog>`, id, state)
}

func lexicalAttribute(t *testing.T, element *xmltree.Element, name string) string {
	t.Helper()
	attr := element.FindAttribute([]byte(name), nil)
	if attr == nil {
		t.Fatalf("no %q attribute", name)
	}
	return string(attr.Value)
}

func parseDocument(t *testing.T, wire string) *dialogevent.Document {
	t.Helper()
	document, err := dialogevent.ParseDocument([]byte(wire))
	if err != nil {
		t.Fatalf("parse dialog-info: %v", err)
	}
	return document
}

func TestDialogInfoCountedProjectionAndOwnedTree(t *testing.T) {
	first := `<dialog id="a" call-id="call&amp;peer@example.test" local-tag="left" remote-tag="right" direction="initiator">` +
		`<state>early</state><duration>39</duration>` +
		`<local><identity display="Alice &amp; Co">sip:alice@example.test</identity><target uri="sip:alice@desk.example.test"/></local>` +
		`<remote><identity display="Bob &quot;External&quot;">sip:bob@example.test</identity><target uri="sip:bob@phone.example.test"/></remote></dialog>`
	wire := documentXML(dialogInfoEntity, "007", "full", first+dialogXML("b", "confirmed"))
	want := dialogevent.DialogInfo{
		ID: "a", CallID: "call&peer@example.test", LocalTag: "left", RemoteTag: "right",
		Direction: "initiator", State: "early", Duration: "39",
		Local:  dialogevent.Participant{Identity: "sip:alice@example.test", Display: "Alice & Co", Target: "sip:alice@desk.example.test"},
		Remote: dialogevent.Participant{Identity: "sip:bob@example.test", Display: `Bob "External"`, Target: "sip:bob@phone.example.test"},
	}
	for _, test := range []struct {
		name, following string
	}{
		{"exact", ""},
		{"guard", "\xff"},
		{"SIP frame", "SIP/2.0 200 OK\r\nContent-Length: 0\r\n\r\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := []byte(wire + test.following)
			counted := source[:len(wire):len(wire)]
			status, err := dialogevent.ParseStatus(counted)
			if err != nil || status.Position == nil {
				t.Fatalf("standalone projection = %+v, %v", status, err)
			}
			document, err := dialogevent.ParseDocument(counted)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(source, []byte(wire+test.following)) {
				t.Fatal("dialog-info parser changed its input or the following bytes")
			}
			clear(source)
			position := status.Position
			if position.State != "full" || position.Entity != dialogInfoEntity || position.Dialog != want ||
				position.Element == nil || string(position.Element.Name) != "dialog" || lexicalAttribute(t, position.Element, "id") != "a" {
				t.Fatalf("first-dialog projection = %+v", position)
			}
			root := document.Root()
			children := root.Children()
			if string(root.Name) != "dialog-info" || lexicalAttribute(t, root, "version") != "007" ||
				document.Version() != 7 || len(children) != 2 || lexicalAttribute(t, children[0], "id") != "a" ||
				lexicalAttribute(t, children[1], "id") != "b" {
				t.Fatalf("separate tree has root %q, version %d and %d children", root.Name, document.Version(), len(children))
			}
			forged := document.Data()
			forged.Dialogs[0].ID = "tampered"
			clear(root.Name)
			clear(position.Element.Name)
			if data := document.Data(); !slices.Equal(data.Dialogs, []dialogevent.DialogInfo{want, {ID: "b", State: "confirmed"}}) {
				t.Fatalf("typed document data = %+v", data)
			}
			if got := document.Status().Position; got == nil || got.Dialog != want || string(got.Element.Name) != "dialog" {
				t.Fatalf("document's independent projection = %+v", got)
			}
		})
	}
}

func TestDialogInfoNamespaceAndEmptyProjection(t *testing.T) {
	prefixed := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<d:dialog-info xmlns:d="` + dialogInfoNS + `" xmlns:e="urn:example:detail" state="full" version="4294967295" entity="` + dialogInfoEntity + `">` +
		`<e:dialog id="foreign"><e:state>terminated</e:state></e:dialog>` +
		`<d:dialog id="real"><d:state>trying</d:state><e:trace value="a&amp;b"/></d:dialog></d:dialog-info>`
	document := parseDocument(t, prefixed)
	position := document.Status().Position
	if position == nil || position.Dialog != (dialogevent.DialogInfo{ID: "real", State: "trying"}) ||
		position.Element == nil || string(position.Element.Name) != "d:dialog" || document.Version() != 4294967295 {
		t.Fatalf("namespaced projection = %+v, version %d", position, document.Version())
	}
	root := document.Root()
	children := root.Children()
	if len(children) != 2 || string(children[0].Name) != "e:dialog" ||
		lexicalAttribute(t, children[1].FindChild([]byte("e:trace"), nil), "value") != "a&amp;b" {
		t.Fatal("lexical tree lost a foreign extension")
	}
	empty := parseDocument(t, documentXML("sip:empty@example.test", "0", "full", "")).Status().Position
	if empty == nil || empty.State != "full" || empty.Entity != "sip:empty@example.test" ||
		empty.Dialog != (dialogevent.DialogInfo{}) || empty.Element != nil {
		t.Fatalf("empty document projection = %+v", empty)
	}
}

func TestDialogInfoRejectsInvalidDocument(t *testing.T) {
	valid := documentXML(dialogInfoEntity, "0", "full", dialogXML("a", "early"))
	for _, test := range []struct{ name, wire string }{
		{"missing namespace", strings.Replace(valid, ` xmlns="`+dialogInfoNS+`"`, "", 1)},
		{"foreign namespace", strings.Replace(valid, dialogInfoNS, "urn:example:foreign", 1)},
		{"XML 1.1", `<?xml version="1.1"?>` + valid},
		{"version overflow", documentXML(dialogInfoEntity, "4294967296", "full", "")},
		{"negative version", documentXML(dialogInfoEntity, "-1", "full", "")},
		{"unknown document state", documentXML(dialogInfoEntity, "0", "complete", "")},
		{"duplicate decoded IDs", documentXML(dialogInfoEntity, "0", "full", dialogXML("a", "early")+dialogXML("&#97;", "confirmed"))},
		{"nonstandard dialog state", documentXML(dialogInfoEntity, "0", "full", dialogXML("a", "active"))},
		{"missing state", documentXML(dialogInfoEntity, "0", "full", `<dialog id="a"/>`)},
		{"missing ID", documentXML(dialogInfoEntity, "0", "full", `<dialog><state>early</state></dialog>`)},
		{"mismatched end QName", strings.Replace(valid, "</dialog-info>", "</Dialog-info>", 1)},
		{"second XML document", valid + valid},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, err := dialogevent.ParseDocument([]byte(test.wire)); err == nil || got != nil {
				t.Fatalf("invalid document produced %v, %v", got, err)
			}
		})
	}
}

func TestDialogInfoApplicationCoherentView(t *testing.T) {
	var view, independent dialogevent.View
	base := parseDocument(t, documentXML(dialogInfoEntity, "4", "full", dialogXML("a", "early")+dialogXML("b", "confirmed")))
	apply := func(view *dialogevent.View, doc *dialogevent.Document, applied, refresh bool) {
		t.Helper()
		if got, err := view.Apply(doc); err != nil || got.Applied != applied || got.RefreshNeeded != refresh {
			t.Fatalf("apply version %d = %+v, %v, want applied=%t refresh=%t", doc.Version(), got, err, applied, refresh)
		}
	}
	apply(&view, base, true, false)
	apply(&independent, base, true, false)
	partial := parseDocument(t, documentXML(dialogInfoEntity, "7", "partial", dialogXML("a", "confirmed")+dialogXML("c", "terminated")))
	apply(&view, partial, true, true)
	late := parseDocument(t, documentXML(dialogInfoEntity, "5", "full", dialogXML("old", "early")))
	apply(&view, late, false, false)
	equal := parseDocument(t, documentXML(dialogInfoEntity, "7", "full", ""))
	apply(&view, equal, false, false)

	entries := view.Dialogs()
	entries[0].ID = "tampered"
	want := map[string]string{"a": "confirmed", "b": "confirmed", "c": "terminated"}
	got := view.Dialogs()
	if len(got) != len(want) {
		t.Fatalf("merged view = %+v", got)
	}
	for _, entry := range got {
		if want[entry.ID] != entry.State {
			t.Fatalf("merged view row = %+v", entry)
		}
		delete(want, entry.ID)
	}
	if version, known := view.Version(); !known || version != 7 {
		t.Fatalf("merged view version = %d, %t", version, known)
	}
	if version, known := independent.Version(); !known || version != 4 || len(independent.Dialogs()) != 2 {
		t.Fatalf("independent view changed: %d, %t, %+v", version, known, independent.Dialogs())
	}
	view.RemoveTerminated()
	if rows := view.Dialogs(); len(rows) != 2 || slices.ContainsFunc(rows, func(row dialogevent.DialogInfo) bool { return row.ID == "c" }) {
		t.Fatalf("view after removing terminated entry = %+v", rows)
	}
	apply(&independent, parseDocument(t, documentXML(dialogInfoEntity, "7", "full", dialogXML("replacement", "proceeding"))), true, false)
	if rows := independent.Dialogs(); !slices.Equal(rows, []dialogevent.DialogInfo{{ID: "replacement", State: "proceeding"}}) {
		t.Fatalf("full gap view = %+v", rows)
	}
	apply(&view, parseDocument(t, documentXML(dialogInfoEntity, "8", "full", "")), true, false)
	if rows := view.Dialogs(); len(rows) != 0 {
		t.Fatalf("empty full document left rows = %+v", rows)
	}
}
