package presence

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/xmltree"
)

func TestRPIDAddRichRollsBackBothNodesAtDocumentByteBound(t *testing.T) {
	doc, err := NewPIDF("sip:publisher@example.test")
	if err != nil {
		t.Fatal(err)
	}
	tuple, err := doc.AddTuple("desk")
	if err != nil {
		t.Fatal(err)
	}
	rootChildren, tupleChildren := doc.Root().Children(), tuple.Element().Children()
	record := RichPresence{ID: "person", Activity: ActivityBusy, Note: strings.Repeat("x", xmltree.MaxInputBytes/2)}
	if err := doc.AddRich(record); !errors.Is(err, ErrInvalidPIDF) || !errors.Is(err, xmltree.ErrLimit) {
		t.Fatalf("oversized rich document error = %v", err)
	}
	if !slices.Equal(rootChildren, doc.Root().Children()) || !slices.Equal(tupleChildren, tuple.Element().Children()) {
		t.Fatal("rejected rich record changed the document")
	}
	record.Note = "line busy"
	if err := doc.AddRich(record); err != nil {
		t.Fatal(err)
	}
	if rich, present := doc.Rich(); !present || rich != record {
		t.Fatalf("retry after rollback = %+v, present=%t", rich, present)
	}
}

func TestRPIDPersonAndCompatibilityNotesOwnSeparateLexicalStorage(t *testing.T) {
	doc, err := NewPIDF("sip:publisher@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.AddRich(RichPresence{ID: "person", Note: "kept"}); err != nil {
		t.Fatal(err)
	}
	root := doc.Root()
	person, scope := firstRichChild(root, pidfAncestorScope(root), pidfQName{pidfDataModelNamespace, "person"})
	note, _ := firstRichChild(person, scope, pidfQName{pidfDataModelNamespace, "note"})
	compatible := doc.Notes()
	if note == nil || len(compatible) != 1 {
		t.Fatal("missing person or compatibility note")
	}
	copy(note.Content, "edit")
	if got := string(compatible[0].Content); got != "kept" {
		t.Fatalf("raw compatibility note after editing the person note = %q", got)
	}
	if rich, present := doc.Rich(); !present || rich.Note != "edit" {
		t.Fatalf("projected rich record = %+v, present=%t", rich, present)
	}
}

const rpidTestRoot = `<presence xmlns="urn:ietf:params:xml:ns:pidf"
xmlns:d="urn:ietf:params:xml:ns:pidf:data-model" xmlns:r="urn:ietf:params:xml:ns:pidf:rpid"
xmlns:x="urn:example:metadata" entity="sip:publisher@example.test">`

func TestRPIDActivitiesIDIsReservedAcrossOccurrences(t *testing.T) {
	const input = rpidTestRoot + `<d:person id="person"><r:activities><r:away/></r:activities>
<r:activities id="Work&#x32;"><r:busy/></r:activities></d:person></presence>`
	doc, err := ParsePIDF([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.validateRichIDs(); err != nil {
		t.Fatal(err)
	}
	if err := doc.AddRich(RichPresence{ID: "Work2"}); !errors.Is(err, ErrInvalidPIDF) {
		t.Fatalf("adding a person with an existing activities ID: %v", err)
	}
	if _, err := doc.AddTuple("Work2"); !errors.Is(err, ErrInvalidPIDF) {
		t.Fatalf("adding a tuple with an existing activities ID: %v", err)
	}
	tuple, err := doc.AddTuple("Desk")
	if err != nil {
		t.Fatal(err)
	}
	if err := tuple.SetID("Work2"); !errors.Is(err, ErrInvalidPIDF) || string(tuple.ID()) != "Desk" {
		t.Fatalf("renaming a tuple to an existing activities ID: %v, id=%q", err, tuple.ID())
	}
}

func TestRPIDKnownIDsValidateOutgoingWithoutInterpretingOpaqueMetadata(t *testing.T) {
	for _, test := range []struct {
		name        string
		children    string
		wantInvalid bool
	}{
		{"missing person ID", `<d:person/>`, true},
		{"invalid person ID", `<d:person id="not an XML ID"/>`, true},
		{"empty optional activities ID", `<d:person id="P"><r:activities id=""/></d:person>`, true},
		{"duplicate tuple and activities", `<tuple id="Same"><status><basic>open</basic></status></tuple>
<d:person id="P"><r:activities id="Same"/></d:person>`, true},
		{"opaque activities", `<d:person id="P"><x:meta><r:activities id="P"/></x:meta></d:person>
<x:metadata><d:person id="not an XML ID"/></x:metadata>`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			doc, err := ParsePIDF([]byte(rpidTestRoot + test.children + "</presence>"))
			if err != nil {
				t.Fatal(err)
			}
			n, err := doc.MarshalTo(make([]byte, 4096))
			if test.wantInvalid {
				if n != 0 || !errors.Is(err, ErrInvalidPIDF) {
					t.Fatalf("outgoing known IDs n=%d err=%v", n, err)
				}
			} else if err != nil || n == 0 {
				t.Fatalf("outgoing metadata n=%d err=%v", n, err)
			}
		})
	}
}
