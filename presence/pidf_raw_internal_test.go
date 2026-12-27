package presence

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestPIDFRawOptionalSubtreesKeepNestedNamesOpaque(t *testing.T) {
	const input = `<p:presence xmlns:p="urn:ietf:params:xml:ns:pidf&#x0;" entity="xmpp:presentity@example.test"/>`
	if _, err := ParsePIDF([]byte(input)); !errors.Is(err, ErrInvalidPIDF) {
		t.Fatalf("invalid XML reference in namespace binding = %v", err)
	}
	wire := []byte(`<p:presence xmlns:p="urn&#58;ietf:params:xml:ns:pidf" xmlns:e="urn:example:pidf" entity="xmpp:presentity@example.test">
<p:future><p:tuple id="hidden"><p:status><p:basic>open</p:basic></p:status></p:tuple><e:𐀀>r&#38;d</e:𐀀></p:future>
<p:tuple id="A&#98;"><p:status><p:new-status><p:basic>open</p:basic></p:new-status><e:state>away</e:state></p:status></p:tuple>
<p:note>visible</p:note>
</p:presence>`)
	doc, err := ParsePIDF(wire)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Tuples()) != 1 || doc.FindTuple("hidden") != nil {
		t.Fatalf("optional subtree contributed a tuple: %+v", doc.Tuples())
	}
	tuple := doc.FindTuple("Ab")
	if tuple == nil || string(tuple.ID()) != "A&#98;" {
		t.Fatalf("tuple lexical ID is unavailable: %+v", tuple)
	}
	if open, present := tuple.Basic(); open || present {
		t.Fatalf("optional status yielded basic: open=%t present=%t", open, present)
	}
	dst := make([]byte, len(wire)+100)
	n, err := doc.MarshalTo(dst)
	if err != nil {
		t.Fatal(err)
	}
	emitted := string(dst[:n])
	for _, want := range []string{
		`xmlns:p="urn&#58;ietf:params:xml:ns:pidf"`,
		`<p:new-status><p:basic>open</p:basic></p:new-status>`,
		`<e:𐀀>r&#38;d</e:𐀀>`,
	} {
		if !strings.Contains(emitted, want) {
			t.Fatalf("PIDF lost %q in %s", want, emitted)
		}
	}
	if strings.Index(emitted, "<p:future>") < strings.Index(emitted, "<p:note>") ||
		string(doc.Root().Children()[0].Name) != "p:future" {
		t.Fatal("marshal failed to reorder the copy with the raw tree unchanged")
	}
}

func TestPIDFRawOutgoingStatusRequiresABasicOrQualifiedValue(t *testing.T) {
	const root = `<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:alice@example.test"><tuple id="A"><status>`
	const end = `</status></tuple></presence>`
	doc, err := ParsePIDF([]byte(root + `<Basic>open</Basic>` + end))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doc.MarshalTo(make([]byte, 256)); !errors.Is(err, ErrInvalidPIDF) {
		t.Fatalf("outgoing uppercase Basic counted as a qualified extension: %v", err)
	}
	if doc, err := ParsePIDF([]byte(root + `<basic>open </basic>` + end)); doc != nil || !errors.Is(err, ErrInvalidPIDF) {
		t.Fatalf("whitespace changed the basic enumeration: doc=%v, error=%v", doc, err)
	}
	const lexical = `<basic>o&#112;en</basic>`
	doc, err = ParsePIDF([]byte(root + lexical + end))
	if err != nil {
		t.Fatal(err)
	}
	if open, present := doc.FindTuple("A").Basic(); !open || !present {
		t.Fatalf("decoded basic reference: open=%v, present=%v", open, present)
	}
	dst := make([]byte, 256)
	n, err := doc.MarshalTo(dst)
	if err != nil || !bytes.Contains(dst[:n], []byte(lexical)) {
		t.Fatalf("basic reference spelling was lost: %v; %q", err, dst[:n])
	}
}

func TestPIDFRawRejectsExpandedNameAndDecodedIDConflicts(t *testing.T) {
	const root = `<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:alice@example.test"`
	for _, input := range []string{
		root + ` xmlns:="urn:example:bad"/>`,
		root + `><tagged:x/></presence>`,
		root + ` xmlns:p="urn:example:one"><p:9bad/></presence>`,
		root + `><tuple id="A"><status><basic>open</basic></status></tuple><tuple id="&#65;"><status><basic>closed</basic></status></tuple></presence>`,
	} {
		if doc, err := ParsePIDF([]byte(input)); doc != nil || !errors.Is(err, ErrInvalidPIDF) {
			t.Fatalf("invalid input %s: doc=%v, error=%v", input, doc, err)
		}
	}
}

func TestPIDFRawAttributeNamespaceAliasesResolveToSameIdentity(t *testing.T) {
	const distinct = `<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:alice@example.test"
 xmlns:a="urn:example:aliased" xmlns:b="urn&#58;example:aliased" xmlns:c="urn:example:other"
 a:shared="a" b:different="b" c:shared="c"/>`
	if _, err := ParsePIDF([]byte(distinct)); err != nil {
		t.Fatal(err)
	}
	duplicate := strings.Replace(distinct, "b:different", "b:shared", 1)
	if doc, err := ParsePIDF([]byte(duplicate)); doc != nil || !errors.Is(err, ErrInvalidPIDF) ||
		!strings.Contains(err.Error(), "duplicate expanded attribute") {
		t.Fatalf("same-namespace duplicate through two prefixes: doc=%v, error=%v", doc, err)
	}
}

func TestPIDFRawRejectsRelativeAndFragmentNamespacesOnOutput(t *testing.T) {
	const root = `<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:alice@example.test" xmlns:e="`
	const body = `"><e:extension><data xmlns="">value</data></e:extension></presence>`
	for _, invalid := range []string{"extensions/state", "urn:example:extension#fragment"} {
		doc, err := ParsePIDF([]byte(root + invalid + body))
		if err != nil {
			t.Fatalf("incoming extension namespace %q was lost: %v", invalid, err)
		}
		if _, err := doc.MarshalTo(make([]byte, 512)); !errors.Is(err, ErrInvalidPIDF) {
			t.Fatalf("outgoing namespace URI %q was accepted: %v", invalid, err)
		}
	}
	valid := "urn:example:extension%23value"
	doc, err := ParsePIDF([]byte(root + valid + body))
	if err != nil {
		t.Fatal(err)
	}
	dst := make([]byte, 512)
	n, err := doc.MarshalTo(dst)
	if err != nil || !bytes.Contains(dst[:n], []byte(`<data xmlns="">value</data>`)) {
		t.Fatalf("valid namespace or default undeclaration lost: %v; %q", err, dst[:n])
	}
}

func TestPIDFRawContactPriorityAndTimestampProfiles(t *testing.T) {
	const raw = `<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:alice@example.test"><tuple id="A"><status><basic>closed</basic></status><contact priority="1.001">mailto:alice@example.test</contact></tuple></presence>`
	doc, entries, err := DecodePIDF([]byte(raw))
	if err != nil || len(entries) != 1 || entries[0].Contact != "mailto:alice@example.test" {
		t.Fatalf("decoding usable contact with out-of-range priority: %v, %v", entries, err)
	}
	tuple := entries[0].Tuple
	if string(tuple.Priority()) != "1.001" {
		t.Fatalf("raw priority = %q", tuple.Priority())
	}
	if _, err := doc.MarshalTo(make([]byte, len(raw)+100)); !errors.Is(err, ErrInvalidPIDF) {
		t.Fatalf("serializing invalid priority = %v", err)
	}
	for _, priority := range []string{"0", "0.", "0.125", "1", "1.", "1.000"} {
		if err := tuple.SetPriority([]byte(priority)); err != nil {
			t.Fatalf("valid priority %q: %v", priority, err)
		}
	}
	for _, priority := range []string{"1.001", "0.0000", "1e-1", "-0.5"} {
		if err := tuple.SetPriority([]byte(priority)); !errors.Is(err, ErrInvalidPIDF) || string(tuple.Priority()) != "1.000" {
			t.Fatalf("invalid priority %q changed %q: %v", priority, tuple.Priority(), err)
		}
	}
	for _, stamp := range []string{
		"2026-01-02T03:04:05,25Z", "2026-01-02T3:04:05Z", "2026-01-02T03:04:05+24:00",
		"2026-01-02T03:04:05+23:60", "2026-01-02t03:04:05Z", "2026-01-02T03:04:05z",
	} {
		if err := tuple.SetTimestamp([]byte(stamp)); !errors.Is(err, ErrInvalidPIDF) {
			t.Fatalf("invalid timestamp %q accepted: %v", stamp, err)
		}
	}
	for _, stamp := range []string{"2016-12-31T23:59:60Z", "2026-01-02T03:04:05.250+02:00"} {
		if err := tuple.SetTimestamp([]byte(stamp)); err != nil || string(tuple.Timestamp()) != stamp {
			t.Fatalf("valid timestamp %q: %v; got %q", stamp, err, tuple.Timestamp())
		}
	}
	for _, contact := range []string{"pres:alice@example.test", "xmpp:alice@example.test", "mailto:alice@example.test"} {
		if err := tuple.SetContact([]byte(contact)); err != nil {
			t.Fatalf("generic absolute contact %q: %v", contact, err)
		}
	}
	dst := make([]byte, len(raw)+100)
	n, err := doc.MarshalTo(dst)
	if err != nil || !bytes.Contains(dst[:n], []byte(`priority="1.000"`)) {
		t.Fatalf("valid priority did not serialize: %v; %q", err, dst[:n])
	}
}
