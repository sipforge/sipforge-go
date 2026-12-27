package sip

import (
	"fmt"
	"strings"
	"testing"
)

func TestEntityScratchKeepsShortListsSmallAndDropsLargeParameterBackings(t *testing.T) {
	const start = "OPTIONS sip:a@example.net SIP/2.0\r\n"
	var parser Parser
	var scratch Scratch
	parse := func(rows string) *Message {
		t.Helper()
		message, err := parser.Parse([]byte(start+rows+"\r\n"), &scratch)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}

	got := parse("Supported: timer\r\n")
	storage := &got.envelope.routing.entity
	if storage.used != 1 || cap(storage.rows[0].entries) >= entityListLimit {
		t.Fatal("one option reserved the full capability list")
	}

	var parameters strings.Builder
	for i := range 64 {
		fmt.Fprintf(&parameters, ";x%d=value", i)
	}
	large := parameters.String()
	got = parse("Content-Type: text/plain" + large + "\r\n")
	if got.HeaderCount() != 1 || len(storage.rows[0].mediaParams) != 64 {
		t.Fatal("parse did not retain the complete typed media value")
	}
	got = parse("Retry-After: 30" + large + "\r\n")
	slot := storage.rows[0]
	if got.HeaderCount() != 1 || len(slot.parameters) != 64 ||
		cap(slot.mediaParams) > retainedRoutingParameters || cap(slot.media.parameters) > retainedRoutingParameters {
		t.Fatal("switching field kinds retained large media backing")
	}
	got = parse("Retry-After: 30" + large + ";duration=bad\r\n")
	if got.HeaderCount() != 0 || storage.used != 0 || cap(slot.parameters) > retainedRoutingParameters {
		t.Fatal("recovering a rejected row retained a typed slot or large parameter backing")
	}
	got = parse("k: path\r\n")
	if got.HeaderCount() != 1 || storage.used != 1 || len(slot.entries) != 1 ||
		string(slot.entries[0]) != "path" || cap(slot.entries) >= entityListLimit {
		t.Fatal("the typed slot did not recover as a short list")
	}
}
