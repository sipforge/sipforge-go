package sip

import (
	"bytes"
	"errors"
	"testing"
)

func TestMessageEnvelopeUsesExactSelectedFrame(t *testing.T) {
	const head = "OPTIONS sip:agent@example.net SIP/2.0\r\n" +
		"X-Before: present\r\nBroken row\r\nX-Note: first\r\n\tsecond\r\n" +
		"c: application/octet-stream;profile=sample\r\n\r\n"
	const payload = "A\x00B\x00"
	const next = "OPTIONS sip:next@example.net SIP/2.0\r\n\r\n"
	const wire = "!" + head + payload + next
	input := []byte(wire)
	end := 1 + len(head) + len(payload)
	var envelope messageEnvelope
	var scratch []byte
	var diagnostics []messageParseFailure
	report := func(failure messageParseFailure) { diagnostics = append(diagnostics, failure) }
	if failure := envelope.parse(input[1:end:end], &scratch, report); failure != nil {
		t.Fatal(failure.cause)
	}
	if len(diagnostics) != 1 || diagnostics[0].section != messageParseHeader || diagnostics[0].line != 3 {
		t.Fatalf("diagnostics = %+v", diagnostics)
	}
	if len(envelope.rows) != 3 || string(envelope.rows[0].name) != "X-Before" ||
		string(envelope.rows[1].value) != "first second" || envelope.rows[2].kind != messageHeaderContentType {
		t.Fatalf("rows = %+v", envelope.rows)
	}
	body := envelope.payload
	if string(body) != payload || cap(body) != len(payload) || &body[0] != &input[1+len(head)] {
		t.Fatalf("body = %q, cap %d", body, cap(body))
	}
	media := envelope.media
	if string(media.major) != "application" || string(media.subtype) != "octet-stream" ||
		len(media.parameters) != 1 || string(media.parameters[0].value) != "sample" {
		t.Fatalf("media = %+v", media)
	}
	if string(input) != wire {
		t.Fatal("parse changed selected or neighboring bytes")
	}
	if failure := envelope.parse(input[end:], &scratch, nil); failure != nil {
		t.Fatal(failure.cause)
	}
	if len(envelope.rows) != 0 || envelope.payload != nil || envelope.media.major != nil || len(scratch) != 0 {
		t.Fatal("reuse retained rows, media or body")
	}
}

func TestMessageEnvelopePrivateFatalStartAndBoundary(t *testing.T) {
	for _, tc := range []struct {
		wire         string
		section      messageParseSection
		line         int
		invalidValue bool
	}{
		{"OPTIONS sip:agent@example.net SIP/3.0\r\n\r\n", messageParseRequestLine, 1, false},
		{"SIP/2.0 099 Trying\r\n\r\n", messageParseStatusLine, 1, true},
		{"SIP/2.0 200 Good\r\n more reason\r\n\r\n", messageParseStatusLine, 2, false},
		{"SIP/2.0 200 Good\r\nX-Test: value\r\n", messageParseEnvelope, 3, false},
	} {
		var envelope messageEnvelope
		var scratch []byte
		failure := envelope.parse([]byte(tc.wire), &scratch, nil)
		if failure == nil || failure.section != tc.section || failure.line != tc.line || failure.invalidValue != tc.invalidValue {
			t.Errorf("parse of %q returned %+v", tc.wire, failure)
		}
		if envelope.start.method != nil || envelope.start.status != 0 || len(envelope.rows) != 0 || envelope.payload != nil {
			t.Errorf("parse failure for %q left a partial envelope", tc.wire)
		}
	}
}

func TestMessageEnvelopePrivateSteadyStateAllocations(t *testing.T) {
	src := []byte("OPTIONS sip:agent@example.net SIP/2.0\r\nX-Name: value\r\nContent-Length: 0\r\n\r\n")
	var envelope messageEnvelope
	var folded []byte
	allocations := testing.AllocsPerRun(100, func() {
		if failure := envelope.parse(src, &folded, nil); failure != nil {
			t.Fatal(failure.cause)
		}
		if string(envelope.start.method) != "OPTIONS" || len(envelope.rows) != 2 {
			t.Fatal("parse lost the method or rows")
		}
	})
	if allocations != 0 {
		t.Fatalf("warmed OPTIONS envelope allocated %g times per parse", allocations)
	}
}

func TestMessageEnvelopePrivateSearchRemoveAndClone(t *testing.T) {
	input := []byte("Team.Sync sip:agent@example.net SIP/2.0\r\n" +
		"X-Note: first\r\nContent-Type: text/plain;profile=sample\r\nx-note: second\r\n\r\nabc\x00")
	var envelope messageEnvelope
	var folded []byte
	if failure := envelope.parse(input, &folded, nil); failure != nil {
		t.Fatal(failure.cause)
	}
	if index := envelope.findHeaderByType(messageHeaderGeneric, 1); index != 2 {
		t.Errorf("inclusive search by type = %d, want 2", index)
	}
	if index := envelope.findHeaderByName([]byte("X-OTHER"), []byte("X-NOTE"), 2); index != 2 {
		t.Errorf("inclusive two-name search = %d, want 2", index)
	}
	if index := envelope.findHeaderByName([]byte("c"), nil, 0); index != -1 {
		t.Errorf("compact alias matched a stored primary name at %d", index)
	}
	if row, ok := envelope.removeHeaderByType(messageHeaderGeneric, 0); !ok || string(row.value) != "first" {
		t.Fatalf("removed row = %+v, %t", row, ok)
	}
	if len(envelope.rows) != 2 || string(envelope.rows[1].value) != "second" {
		t.Fatalf("remaining rows = %+v", envelope.rows)
	}
	clone := envelope.clone()
	envelope.reset()
	clear(input)
	target := clone.start.targetURI()
	if string(clone.start.method) != "Team.Sync" || target.scheme() != "sip" || target.sip == nil ||
		string(target.sip.host.text) != "example.net" || string(clone.rows[1].value) != "second" ||
		string(clone.payload) != "abc\x00" || string(clone.media.parameters[0].value) != "sample" {
		t.Fatalf("clone lost data: %+v", clone)
	}
}

func TestMessageHeaderScratchKeepsGrowthAfterRecoverableFold(t *testing.T) {
	const previous = "earlier folded value"
	original := []byte(previous)
	scratch := original[:len(original):len(original)]
	invalid := []byte("X-Bad: first\r\n\tbroken\x00value\r\n")
	if _, consumed, _, err := scanMessageHeader(invalid, &scratch); err == nil || consumed != len(invalid) {
		t.Fatalf("malformed folded row consumed %d, error %v", consumed, err)
	}
	if string(scratch) != previous || cap(scratch) <= len(original) || string(original) != previous {
		t.Fatalf("scratch lost grown capacity or previous row: len %d, cap %d, value %q", len(scratch), cap(scratch), scratch)
	}
	grown := &scratch[0]
	row, _, _, err := scanMessageHeader([]byte("X-Next: one\r\n\ttwo\r\n"), &scratch)
	if err != nil || string(row.value) != "one two" || &scratch[0] != grown ||
		string(scratch[:len(previous)]) != previous || string(original) != previous {
		t.Fatalf("next row did not reuse scratch safely: %q, %v", row.value, err)
	}
}

func TestMessagePrivateApplicationBodyClone(t *testing.T) {
	payload := []byte("A\x00B")
	message, err := Parse([]byte("SIP/2.0 200 Good\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	application := newTestMessageApplicationBody(payload)
	message.body = &messageBody{
		media:       messageMediaType{major: []byte("application"), subtype: []byte("octet-stream")},
		application: &application,
	}
	clone, err := message.Clone()
	if err != nil {
		t.Fatal(err)
	}
	clear(payload)
	bound, err := clone.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	dst := make([]byte, bound)
	n, err := clone.WriteToBuffer(dst)
	if err != nil || !bytes.HasSuffix(dst[:n], []byte("\r\n\r\nA\x00B")) {
		t.Fatalf("cloned application body encoded %d bytes: %q, %v", n, dst, err)
	}
	rejected := errors.New("copy failed")
	message.body.application.duplicate = func() (messageApplicationBody, error) {
		return messageApplicationBody{}, rejected
	}
	if clone, err := message.Clone(); clone != nil || !errors.Is(err, rejected) {
		t.Fatalf("failed application copy returned %v, %v", clone, err)
	}
}

func newTestMessageApplicationBody(payload []byte) messageApplicationBody {
	return messageApplicationBody{
		write: func(dst []byte) (int, error) { return copy(dst, payload), nil },
		duplicate: func() (messageApplicationBody, error) {
			return newTestMessageApplicationBody(bytes.Clone(payload)), nil
		},
		maxBytes: len(payload), hasMaxBytes: true,
	}
}
