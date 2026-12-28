package recording

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/xmltree"
)

const recordingTestDeclaration = `<?xml version='1.0' encoding='utf-8'?>`

func recordingTestDocument(contents string) []byte {
	return []byte(recordingTestDeclaration + `<recording xmlns="` + MetadataNamespace + `">` + contents + `</recording>`)
}

func TestParseRecordingMetadataOwnsOrderedFieldsAndExtensions(t *testing.T) {
	payload := []byte("\xef\xbb\xbf" + recordingTestDeclaration + `
<r:recording xmlns:r="urn:ietf:params:xml:ns:recording:&#49;" xmlns:x="urn:test:foreign">
  <r:stream stream_id="YQ==" session_id="cw=="><r:label>канал&amp;&#x31;</r:label></r:stream>
  <x:stream><r:stream stream_id="ignored-nested-core"/></x:stream>
  <r:stream xmlns:r="urn:test:rebound" stream_id="ignored-rebinding"/>
  <r:stream stream_id="Yg=="><x:label>ignored</x:label></r:stream>
  <x:datamode>partial</x:datamode>
</r:recording>`)
	doc, err := ParseMetadata(payload)
	if err != nil {
		t.Fatal(err)
	}
	clear(payload)
	want := []MetadataStream{{ID: "YQ==", SessionID: "cw==", Label: "канал&1"}, {ID: "Yg=="}}
	if doc.Mode != MetadataComplete || !slices.Equal(doc.Streams, want) {
		t.Fatalf("mode = %q, streams = %+v", doc.Mode, doc.Streams)
	}
	tree := doc.Root()
	if string(tree.Name) != "r:recording" || len(tree.Children()) != 5 || string(tree.Children()[1].Name) != "x:stream" {
		t.Fatal("lexical tree lost ownership, order or extension content")
	}
	clear(tree.Name)
	if string(doc.Root().Name) != "r:recording" {
		t.Fatal("editing a tree copy changed the stored recording document")
	}
}

func TestParseRecordingMetadataRejectsInvalidCountedDocuments(t *testing.T) {
	for _, test := range []struct {
		name, payload string
	}{
		{"missing encoding", `<?xml version="1.0"?><recording xmlns="urn:ietf:params:xml:ns:recording:1"/>`},
		{"non-UTF-8 declaration", `<?xml version="1.0" encoding="ISO-8859-1"?><recording xmlns="urn:ietf:params:xml:ns:recording:1"/>`},
		{"not an XML declaration", `<?xml-stylesheet encoding="UTF-8"?><recording xmlns="urn:ietf:params:xml:ns:recording:1"/>`},
		{"wrong namespace", recordingTestDeclaration + `<recording xmlns="urn:test:foreign"/>`},
		{"undeclared root prefix", recordingTestDeclaration + `<r:recording/>`},
		{"nested recording document", string(recordingTestDocument(`<recording/>`))},
		{"case mismatch in end tag", recordingTestDeclaration + `<recording xmlns="urn:ietf:params:xml:ns:recording:1"></Recording>`},
		{"unbound prefix in extension", string(recordingTestDocument(`<x:extension/>`))},
		{"duplicate expanded attributes", string(recordingTestDocument(`<stream xmlns:a="urn:id" xmlns:b="urn:id" stream_id="YQ==" a:attr="1" b:attr="2"/>`))},
		{"unexpected mode", string(recordingTestDocument(`<datamode>Partial</datamode>`))},
		{"duplicate mode", string(recordingTestDocument(`<datamode>complete</datamode><datamode>partial</datamode>`))},
		{"missing stream ID", string(recordingTestDocument(`<stream/>`))},
		{"foreign stream ID", string(recordingTestDocument(`<stream xmlns:x="urn:test" x:stream_id="YQ=="/>`))},
		{"duplicate label", string(recordingTestDocument(`<stream stream_id="YQ=="><label>1</label><label>2</label></stream>`))},
		{"surplus counted input", string(recordingTestDocument(``)) + "\x00"},
		{"invalid UTF-8", string(recordingTestDocument(`<stream stream_id="` + "\xff" + `"/>`))},
	} {
		t.Run(test.name, func(t *testing.T) {
			if result, err := ParseMetadata([]byte(test.payload)); !errors.Is(err, ErrInvalidMetadata) || result.Root() != nil {
				t.Fatalf("parse got %+v, %v", result, err)
			}
		})
	}
	if _, err := ParseMetadata(make([]byte, xmltree.MaxInputBytes+1)); !errors.Is(err, xmltree.ErrLimit) {
		t.Fatalf("got %v for oversized input", err)
	}
}

func TestRecordingSnapshotRequestDocuments(t *testing.T) {
	for _, reason := range []string{"", "   ", "  потеря & <поток> \"A\"\r\n\t"} {
		wire, err := NewSnapshotRequest(reason)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(wire, []byte(`<?xml version="1.0" encoding="UTF-8"?>`)) {
			t.Fatal("snapshot requests require an outgoing UTF-8 declaration")
		}
		if reason == "" && bytes.Contains(wire, []byte("requestreason")) {
			t.Fatal("empty reason was emitted")
		}
		got, err := ParseSnapshotRequest(wire)
		if err != nil || got != reason {
			t.Fatalf("round trip got %q, %v, want %q", got, err, reason)
		}
	}
	prefixed := `<q:requestsnapshot xmlns:q="` + MetadataNamespace + `" xmlns:x="urn:test:foreign"><q:requestreason xml:lang="en">lost &amp; restored</q:requestreason><x:requestreason>ignore</x:requestreason></q:requestsnapshot>`
	if reason, err := ParseSnapshotRequest([]byte(prefixed)); err != nil || reason != "lost & restored" {
		t.Fatalf("prefixed request got %q, %v", reason, err)
	}
	for _, wire := range []string{
		`<requestsnapshot/>`,
		`<requestsnapshot xmlns="` + MetadataNamespace + `"><requestreason/><requestreason/></requestsnapshot>`,
		`<requestsnapshot xmlns="` + MetadataNamespace + `"><requestreason><nested/></requestreason></requestsnapshot>`,
		`<requestsnapshot xmlns="` + MetadataNamespace + `"><datamode>complete</datamode></requestsnapshot>`,
		string(recordingTestDocument(``)),
	} {
		if _, err := ParseSnapshotRequest([]byte(wire)); !errors.Is(err, ErrInvalidMetadata) {
			t.Fatalf("got %v for a malformed request", err)
		}
	}
	for _, reason := range []string{"bad\x00", "bad\xff", "bad\uffff"} {
		if _, err := NewSnapshotRequest(reason); !errors.Is(err, ErrInvalidMetadata) {
			t.Fatalf("got %v for an invalid reason", err)
		}
	}
	if _, err := NewSnapshotRequest(strings.Repeat("&", xmltree.MaxInputBytes/4)); !errors.Is(err, xmltree.ErrLimit) {
		t.Fatalf("got %v for a reason exceeding the escaped output bound", err)
	}
}

func TestRecordingMetadataSupportsApplicationOwnedIdentityAndBaseline(t *testing.T) {
	var state map[string]MetadataStream
	apply := func(contents string) bool {
		t.Helper()
		doc, err := ParseMetadata(recordingTestDocument(contents))
		if err != nil {
			t.Fatal(err)
		}
		next := make(map[string]MetadataStream)
		if doc.Mode == MetadataPartial {
			if state == nil {
				return false
			}
			maps.Copy(next, state)
		}
		for _, stream := range doc.Streams {
			if prior, ok := state[stream.ID]; ok && prior.SessionID != stream.SessionID {
				return false
			}
			next[stream.ID] = stream
		}
		state = next
		return true
	}
	const partial = `<datamode>partial</datamode>`
	const original = `<stream stream_id="YQ==" session_id="cw=="><label>first</label></stream>`
	const changed = `<stream stream_id="YQ==" session_id="cw=="><label>second</label></stream>`
	const conflicting = `<stream stream_id="YQ==" session_id="dA=="/>`
	if apply(partial+changed) || !apply(original) || !apply(partial+original) || apply(partial+conflicting) || !apply(partial+changed) {
		t.Fatal("fixture could not preserve shared identity and reject a conflicting use")
	}
	if state["YQ=="].Label != "second" {
		t.Fatal("fixture lost the current partial update")
	}
	state = nil
	request, err := NewSnapshotRequest("baseline unavailable")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseSnapshotRequest(request); err != nil || state != nil {
		t.Fatal("snapshot request unexpectedly restored a baseline")
	}
	if !apply(changed) || !apply(partial+original) || state["YQ=="].Label != "first" {
		t.Fatal("fixture could not consume the separate replacement baseline")
	}
}
