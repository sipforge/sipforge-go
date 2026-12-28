package sip_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestReplacesCountedHeaderRoundTrip(t *testing.T) {
	input := []byte(`Call-a@Example.TEST;FROM-tag=Far-Upper;TO-tag=Near-Lower;EARLY-ONLY;x-note="hold;a,b";x-flag`)
	identity, err := sip.ParseReplaces(input)
	if err != nil {
		t.Fatal(err)
	}
	for i := range input {
		input[i] = 'x'
	}
	requireReplacesIdentity(t, identity)
	row, err := sip.NewReplacesHeader(identity)
	if err != nil {
		t.Fatal(err)
	}
	identity.CallID[0] = 'x'
	identity.Parameters[0].Value[1] = 'x'

	method, err := sip.NewMethod([]byte("INVITE"))
	if err != nil {
		t.Fatal(err)
	}
	target, err := sip.ParseURI([]byte("sip:new-party@example.test"), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	invite, err := sip.NewRequest(method, target)
	if err != nil {
		t.Fatal(err)
	}
	if err := invite.AppendHeader(row); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1024)
	n, err := invite.WriteToBuffer(buf)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := sip.Parse(buf[:n:n])
	if err != nil {
		t.Fatal(err)
	}
	var replacements int
	for i := range parsed.HeaderCount() {
		field, _ := parsed.HeaderAt(i)
		if !bytes.EqualFold(field.WireName(), []byte("Replaces")) {
			continue
		}
		replacements++
		value, ok := field.Replaces()
		if !ok {
			t.Fatalf("wire Replaces could not be projected: %q", field.Value())
		}
		requireReplacesIdentity(t, value)
	}
	if replacements != 1 {
		t.Fatalf("found %d Replaces fields in %q", replacements, buf[:n])
	}
}

func requireReplacesIdentity(t *testing.T, got sip.ReplacesValue) {
	t.Helper()
	if string(got.CallID) != "Call-a@Example.TEST" || string(got.FromTag) != "Far-Upper" || string(got.ToTag) != "Near-Lower" || !got.EarlyOnly {
		t.Fatalf("Replaces identity lost field spelling or early-only: %+v", got)
	}
	if len(got.Parameters) != 2 || string(got.Parameters[0].Name) != "x-note" || !got.Parameters[0].HasValue ||
		string(got.Parameters[0].Value) != `"hold;a,b"` || string(got.Parameters[1].Name) != "x-flag" || got.Parameters[1].HasValue {
		t.Fatalf("Replaces extension parameters = %+v", got.Parameters)
	}
}

func TestReplacesRejectsInvalidCardinalityAndTokens(t *testing.T) {
	for _, test := range []struct {
		name, value string
	}{
		{"missing Call-ID", ";to-tag=Near;from-tag=Far"},
		{"missing local tag", "Call-a;from-tag=Far"},
		{"missing remote tag", "Call-a;to-tag=Near"},
		{"duplicate local tag with name case variation", "Call-a;to-tag=Near;TO-TAG=near;from-tag=Far"},
		{"duplicate remote tag", "Call-a;to-tag=Near;from-tag=Far;from-tag=Other"},
		{"empty tag", "Call-a;to-tag=;from-tag=Far"},
		{"quoted tag", `Call-a;to-tag="Near";from-tag=Far`},
		{"multiple identities", "Call-a;to-tag=Near;from-tag=Far,Call-b;to-tag=Another;from-tag=Other"},
		{"valued early-only", "Call-a;to-tag=Near;from-tag=Far;early-only=yes"},
		{"duplicated early-only", "Call-a;to-tag=Near;from-tag=Far;early-only;EARLY-ONLY"},
		{"line injection", "Call-a;to-tag=Near;from-tag=Far\r\nInjected: yes"},
		{"embedded NUL", "Call-a;to-tag=Near;from-tag=Far\x00"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := sip.ParseReplaces([]byte(test.value)); err == nil {
				t.Fatalf("accepted invalid Replaces %q", test.value)
			}
			if !strings.ContainsAny(test.value, "\r\n\x00") {
				row, err := sip.NewGenericHeader([]byte("Replaces"), []byte(test.value))
				if err != nil {
					t.Fatal(err)
				}
				if got, ok := row.Replaces(); ok {
					t.Fatalf("projected invalid Replaces: %+v", got)
				}
			}
		})
	}
}
