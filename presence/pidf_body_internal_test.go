package presence

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/xmltree"
)

func TestPIDFBodySnapshotsEntriesBeforeCallingClock(t *testing.T) {
	const entity = "sip:publisher@example.test"
	const desk = "sip:desk@example.test"
	entries := []TupleStatus{
		{ID: "one", Open: true, Contact: desk},
		{ID: "two"},
	}
	calls := 0
	body, err := BuildPIDF(entity, entries, PIDFBodyOptions{Now: func() time.Time {
		calls++
		entries[0].Contact = "sip:changed@example.test"
		entries[1] = TupleStatus{ID: "one", Open: true}
		return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, status, err := DecodePIDF(body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(status) != 2 || status[0].ID != "one" || !status[0].Open || status[0].Contact != desk ||
		status[1].ID != "two" || status[1].Open || status[1].Contact != "" {
		t.Fatalf("clock called %d times and produced status %+v", calls, status)
	}
}

func TestPIDFBodyProjectsContactURIAndPreservesLexicalWhitespace(t *testing.T) {
	const entity = "sip:publisher@example.test"
	const desk = "sip:desk@example.test"
	const lexicalContact = "&#x20;" + desk + " &#x9;"
	const input = `<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="` + entity + `">
<tuple id="one"><s:status xmlns:s="urn:ietf:params:xml:ns:pidf">
<b:basic xmlns:b="urn:ietf:params:xml:ns:pidf">open</b:basic></s:status>
<c:contact xmlns:c="urn:ietf:params:xml:ns:pidf">` + lexicalContact + `</c:contact></tuple></presence>`
	_, status, err := DecodePIDF([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(status) != 1 || !status[0].Open || status[0].Contact != desk || string(status[0].Tuple.Contact()) != lexicalContact {
		t.Fatalf("unexpected typed status or lexical contact: %+v", status)
	}
	body, err := BuildPIDF(entity, status, PIDFBodyOptions{DisableTimestamps: true})
	if err != nil {
		t.Fatal(err)
	}
	_, rebuilt, err := DecodePIDF(body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(rebuilt) != 1 || rebuilt[0].Contact != desk || string(rebuilt[0].Tuple.Contact()) != desk {
		t.Fatalf("typed round trip retained lexical whitespace: %+v", rebuilt)
	}
	padded := []TupleStatus{{Contact: " " + desk}}
	if body, err := BuildPIDF(entity, padded, PIDFBodyOptions{}); body != nil || !errors.Is(err, ErrInvalidPIDF) {
		t.Fatalf("expected padded typed URI to fail, body=%v err=%v", body, err)
	}
}

func TestPIDFBodyElementBudgetUsesActualTupleShape(t *testing.T) {
	const entity = "sip:publisher@example.test"
	plain := make([]TupleStatus, (xmltree.MaxInputElements-1)/3)
	if _, err := validatePIDFBody(entity, plain, false); err != nil {
		t.Fatalf("plain tuples within the element bound: %v", err)
	}
	if _, err := validatePIDFBody(entity, plain, true); !errors.Is(err, xmltree.ErrLimit) {
		t.Fatalf("the same tuples with timestamps exceed the element bound, got %v", err)
	}
	for i := range plain {
		plain[i].Contact = entity
	}
	if _, err := validatePIDFBody(entity, plain, false); !errors.Is(err, xmltree.ErrLimit) {
		t.Fatalf("the same tuples with contacts exceed the element bound, got %v", err)
	}
}

func TestPIDFBodyEscapingCountsTowardWireBudget(t *testing.T) {
	const entity = "sip:publisher@example.test"
	// Input text fits, but escaping each query separator expands the XML
	// past its byte budget.
	contact := "https://example.test/?q=" + strings.Repeat("a&", xmltree.MaxInputBytes/16)
	entries := []TupleStatus{
		{ID: "a", Contact: contact},
		{ID: "b", Contact: contact},
		{ID: "c", Contact: contact},
		{ID: "d", Contact: contact},
	}
	if _, err := validatePIDFBody(entity, entries, false); err != nil {
		t.Fatalf("unescaped payload should fit the preflight bound: %v", err)
	}
	body, err := BuildPIDF(entity, entries, PIDFBodyOptions{DisableTimestamps: true})
	if body != nil || !errors.Is(err, xmltree.ErrLimit) || !errors.Is(err, ErrInvalidPIDF) {
		t.Fatalf("oversized encoded document returned a body=%t and error=%v", body != nil, err)
	}
}

func TestPIDFRichBodySharesTupleElementAndIDBudgets(t *testing.T) {
	const entity = "pres:publisher@example.test"
	entries := make([]TupleStatus, (xmltree.MaxInputElements-1)/3)
	entries[0].Rich = RichPresence{Activity: ActivityBusy}
	if _, err := validatePIDFBody(entity, entries, false); !errors.Is(err, xmltree.ErrLimit) {
		t.Fatalf("adding a person to a document at the element limit: %v", err)
	}

	duplicates := []TupleStatus{{ID: "shared", Rich: RichPresence{ID: "shared", Activity: ActivityBusy}}}
	if body, err := BuildPIDF(entity, duplicates, PIDFBodyOptions{DisableTimestamps: true}); body != nil || !errors.Is(err, ErrInvalidPIDF) {
		t.Fatalf("duplicate tuple and person ID: body=%v err=%v", body, err)
	}
}

func TestPIDFAddOrRenameTupleRespectsExistingPersonID(t *testing.T) {
	doc, err := NewPIDF("pres:publisher@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.AddRich(RichPresence{ID: "person", Activity: ActivityBusy}); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.AddTuple("person"); !errors.Is(err, ErrInvalidPIDF) {
		t.Fatalf("adding a tuple with the person's ID: %v", err)
	}
	tuple, err := doc.AddTuple("separate")
	if err != nil {
		t.Fatal(err)
	}
	if err := tuple.SetID("person"); !errors.Is(err, ErrInvalidPIDF) || string(tuple.ID()) != "separate" {
		t.Fatalf("renaming a tuple to a person's ID: ID=%q err=%v", tuple.ID(), err)
	}
}

func TestPIDFCompatibilityNotesPreserveLeadingWhitespace(t *testing.T) {
	for _, tc := range []struct {
		name, note string
		tuple      bool
	}{
		{name: "root", note: "   "},
		{name: "tuple", note: "  away", tuple: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := NewPIDF("pres:publisher@example.test")
			if err != nil {
				t.Fatal(err)
			}
			if tc.tuple {
				tuple, err := doc.AddTuple("first")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := tuple.AddNote(tc.note, "en"); err != nil {
					t.Fatal(err)
				}
			} else if _, err := doc.AddNote(tc.note, "en"); err != nil {
				t.Fatal(err)
			}
			size, err := doc.Root().EncodedSize(true)
			if err != nil {
				t.Fatal(err)
			}
			dst := make([]byte, size)
			n, err := doc.MarshalTo(dst)
			if err != nil {
				t.Fatal(err)
			}
			decoded, _, err := DecodePIDF(dst[:n])
			if err != nil {
				t.Fatal(err)
			}
			if rich, present := decoded.Rich(); !present || rich.Note != tc.note {
				t.Fatalf("compatibility note = %q, present=%t, want %q", rich.Note, present, tc.note)
			}
		})
	}
}
