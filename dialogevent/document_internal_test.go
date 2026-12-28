package dialogevent

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/xmltree"
)

func TestDialogDocumentScopedNamesAndParticipantProjection(t *testing.T) {
	input := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<d:dialog-info xmlns:d="urn:ietf:params:xml:ns:dialog-in&#102;o" xmlns:e="urn:example:detail"` +
		` version="+0007" state="partial" entity="sip:observer@example.test">` +
		`<d:dialog xmlns:d="urn:example:overridden" id="external"><d:state>opaque</d:state></d:dialog>` +
		`<e:dialog><d:dialog id="nested"><d:state>early</d:state></d:dialog></e:dialog>` +
		`<d:dialog id="visible" direction="recipient">` +
		`<d:state event="rejected">terminated</d:state><d:duration>18446744073709551616</d:duration>` +
		`<d:local><e:identity>ignored</e:identity><d:identity display-name="Desk&#9;&amp; Phone">sip:desk@example.test</d:identity>` +
		`<d:identity>tel:+12125551234</d:identity><d:target uri="sip:desk@target.example.test"><d:param pname="sip.rendering" pval="no"/></d:target></d:local>` +
		`<e:Ϳextension value="plain"/></d:dialog></d:dialog-info>`
	doc, err := ParseDocument([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	if got := doc.Data(); got.Version != 7 || got.State != "partial" || len(got.Dialogs) != 1 {
		t.Fatalf("dialog-info data = %+v", got)
	}
	position := doc.Status().Position
	if position.Dialog.ID != "visible" || position.Dialog.Direction != "recipient" || position.Dialog.Duration != "18446744073709551616" ||
		position.Dialog.Local != (Participant{Identity: "sip:desk@example.test", Display: "Desk\t& Phone", Target: "sip:desk@target.example.test"}) {
		t.Fatalf("first projected position = %+v", position)
	}
	children := position.Element.Children()
	if stateEvent, _ := readDialogAttribute(children[0], "event"); stateEvent != "rejected" ||
		string(children[len(children)-1].Name) != "e:Ϳextension" || string(children[2].Children()[3].Children()[0].Name) != "d:param" {
		t.Fatal("lexical dialog omitted an extension, state event or target parameter")
	}
}

func TestDialogDocumentRejectsInvalidExpandedNames(t *testing.T) {
	for _, test := range []struct{ name, extension string }{
		{"same namespace through two prefixes", `<detail xmlns:a="urn:example:detail" xmlns:b="urn:example:detai&#108;" a:flag="first" b:flag="second"/>`},
		{"unbound element prefix", `<unbound:detail/>`},
		{"unbound attribute prefix", `<detail unbound:flag="value"/>`},
		{"invalid QName", `<e:01 xmlns:e="urn:example:detail"/>`},
		{"reserved namespace prefix", `<detail xmlns:xmlns="urn:example:detail"/>`},
		{"empty qualified binding", `<detail xmlns:e=""/>`},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := `<dialog-info xmlns="` + Namespace + `" version="0" state="full" entity="sip:observer@example.test">` + test.extension + `</dialog-info>`
			if doc, err := ParseDocument([]byte(input)); doc != nil || !errors.Is(err, ErrInvalidDocument) {
				t.Fatalf("ParseDocument = %v, %v", doc, err)
			}
		})
	}
}

func TestDialogDocumentRetainsXMLResourceError(t *testing.T) {
	if _, err := ParseDocument(make([]byte, xmltree.MaxInputBytes+1)); !errors.Is(err, xmltree.ErrLimit) || !errors.Is(err, ErrInvalidDocument) {
		t.Fatalf("oversized document returned %v", err)
	}
}

func TestDialogDocumentGenericURIFragment(t *testing.T) {
	const root = `<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" state="full" version="0" entity="`
	for _, test := range []struct {
		uri   string
		valid bool
	}{
		{"https://example.test/contacts#alice%23desktop", true},
		{"https://example.test/contacts#alice#desktop", false},
	} {
		_, parseErr := ParseDocument([]byte(root + test.uri + `"/>`))
		_, buildErr := BuildBody(DocumentData{Entity: test.uri, State: "full"})
		if (parseErr == nil) != test.valid || (buildErr == nil) != test.valid {
			t.Errorf("%s: parse %v, build %v", test.uri, parseErr, buildErr)
		}
	}
}
