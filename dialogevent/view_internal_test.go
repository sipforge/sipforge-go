package dialogevent

import (
	"errors"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/xmltree"
)

func TestDialogViewRejectsOverCapacityWithoutAdvancing(t *testing.T) {
	const entity = "sip:alice@example.test"
	large := strings.Repeat("x", xmltree.MaxInputBytes/2+32)
	first := DialogInfo{ID: "a", CallID: large, State: "early"}
	second := DialogInfo{ID: "b", CallID: large, State: "confirmed"}
	parse := func(state string, version uint32, row DialogInfo) *Document {
		t.Helper()
		body, err := BuildBody(DocumentData{
			Entity: entity, State: state, Version: version, Dialogs: []DialogInfo{row},
		})
		if err != nil {
			t.Fatal(err)
		}
		document, err := ParseDocument(body.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		return document
	}

	var view View
	if _, err := view.Apply(parse("full", 4, first)); err != nil {
		t.Fatal(err)
	}
	if update, err := view.Apply(parse("partial", 8, second)); !errors.Is(err, xmltree.ErrLimit) || update != (ViewUpdate{}) {
		t.Fatalf("oversized partial update = %+v, %v", update, err)
	}
	version, ok := view.Version()
	if rows := view.Dialogs(); !ok || version != 4 || len(rows) != 1 || rows[0] != first {
		t.Fatal("rejected update changed the version or rows")
	}
	update, err := view.Apply(parse("full", 8, second))
	if err != nil || !update.Applied || update.RefreshNeeded {
		t.Fatalf("full replacement = %+v, %v", update, err)
	}
	if rows := view.Dialogs(); len(rows) != 1 || rows[0] != second {
		t.Fatal("full replacement did not recover capacity")
	}
}

func TestDialogBodyEnforcesEscapedXMLSize(t *testing.T) {
	body, err := BuildBody(DocumentData{
		Entity: "sip:alice@example.test", State: "full",
		Dialogs: []DialogInfo{{ID: "a", State: "early", CallID: strings.Repeat(`"`, xmltree.MaxInputBytes/4)}},
	})
	if !errors.Is(err, xmltree.ErrLimit) || body != nil {
		t.Fatalf("oversized escaped XML body = %p, %v", body, err)
	}
}
