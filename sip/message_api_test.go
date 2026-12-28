package sip_test

import (
	"bytes"
	"errors"
	"math"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func publicMethod(t *testing.T, token string) sip.Method {
	t.Helper()
	m, err := sip.NewMethod([]byte(token))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func publicURI(t *testing.T, reference []byte) *sip.URI {
	t.Helper()
	u, err := sip.ParseURI(reference, sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestMessagePublicMethodIdentityAndLifetime(t *testing.T) {
	for _, tt := range []struct {
		token string
		kind  sip.MethodKind
	}{
		{"INVITE", sip.MethodInvite}, {"ACK", sip.MethodAck},
		{"OPTIONS", sip.MethodOptions}, {"BYE", sip.MethodBye},
		{"CANCEL", sip.MethodCancel}, {"REGISTER", sip.MethodRegister},
		{"Invite", sip.MethodExtension}, {"Team.Sync", sip.MethodExtension},
	} {
		t.Run(tt.token, func(t *testing.T) {
			m := publicMethod(t, tt.token)
			if m.Kind() != tt.kind || string(m.Token()) != tt.token || !m.Equal(publicMethod(t, tt.token)) {
				t.Fatalf("method = %q, kind %v", m.Token(), m.Kind())
			}
		})
	}
	if publicMethod(t, "Team.Sync").Equal(publicMethod(t, "team.sync")) {
		t.Fatal("extension method equality ignored case")
	}
	for _, token := range []string{"", "NO SPACE", "bad/method", "bad\r\nrow"} {
		if got, err := sip.NewMethod([]byte(token)); err == nil || got.Kind() != sip.MethodInvalid {
			t.Errorf("NewMethod(%q) = %q, %v", token, got.Token(), err)
		}
		if got, err := sip.BorrowMethod([]byte(token)); err == nil || got.Kind() != sip.MethodInvalid {
			t.Errorf("BorrowMethod(%q) = %q, %v", token, got.Token(), err)
		}
	}

	const token = "Team.Sync"
	storage := []byte(token + "guard")
	borrowed, err := sip.BorrowMethod(storage[:len(token)])
	if err != nil {
		t.Fatal(err)
	}
	if view := borrowed.Token(); len(view) != len(token) || cap(view) != len(view) || &view[0] != &storage[0] {
		t.Fatal("method token must borrow exactly its counted span")
	}
	copied := borrowed.Clone()
	owned, err := sip.NewMethod(storage[:len(token)])
	if err != nil {
		t.Fatal(err)
	}
	clear(storage[:len(token)])
	if string(copied.Token()) != token || string(owned.Token()) != token || string(storage[len(token):]) != "guard" {
		t.Fatal("owned method values depend on released token storage")
	}
}

func TestMessagePublicRequestConstructionOwnsStartLine(t *testing.T) {
	token := []byte("Team.Sync")
	method, err := sip.BorrowMethod(token)
	if err != nil {
		t.Fatal(err)
	}
	targetBytes := []byte("sips:alice@example.net")
	target := publicURI(t, targetBytes)
	message, err := sip.NewRequest(method, target)
	if err != nil {
		t.Fatal(err)
	}
	clear(token)
	clear(targetBytes)
	if !message.IsRequest() || message.StatusCode() != 0 || string(message.Method().Token()) != "Team.Sync" ||
		message.Method().Kind() != sip.MethodExtension {
		t.Fatal("request lost its independent method or kind")
	}
	cloned, err := message.Clone()
	if err != nil {
		t.Fatal(err)
	}
	methodView := cloned.Method().Token()
	if string(methodView) != "Team.Sync" || cap(methodView) != len(methodView) {
		t.Fatalf("cloned method view = %q with capacity %d", methodView, cap(methodView))
	}

	view := message.RequestURI()
	if view == nil || view.Scheme() != "sips" {
		t.Fatalf("unexpected request target %v", view)
	}
	sipTarget, ok := view.AsSIPURI()
	if !ok {
		t.Fatal("request target is not a SIP URI")
	}
	if err := sipTarget.SetScheme(sip.SchemeSIP); err != nil {
		t.Fatal(err)
	}
	if got := message.RequestURI(); got == view || got.Scheme() != "sips" {
		t.Fatal("editing the request target view changed the message")
	}
	requireMessageWire(t, message, "Team.Sync sips:alice@example.net SIP/2.0\r\nContent-Length: 0\r\n\r\n")

	method = publicMethod(t, "OPTIONS")
	for _, invalid := range []*sip.URI{nil, {}, publicURI(t, []byte("<sip:alice@example.net>"))} {
		if got, err := sip.NewRequest(method, invalid); got != nil || err == nil {
			t.Errorf("accepted missing, invalid, or wrapped target: %v, %v", got, err)
		}
	}
	if got, err := sip.NewRequest(sip.Method{}, publicURI(t, []byte("sip:alice@example.net"))); got != nil || err == nil {
		t.Error("accepted a request without a method")
	}

	for _, reference := range []string{"tel:+12025550123", "https://example.net/resource"} {
		u := publicURI(t, []byte(reference))
		got, err := sip.NewRequest(method, u)
		if err != nil || got.RequestURI().Kind() != u.Kind() {
			t.Fatalf("constructing request for %q: %v", reference, err)
		}
		requireMessageWire(t, got, "OPTIONS "+reference+" SIP/2.0\r\nContent-Length: 0\r\n\r\n")
	}
}

func TestMessagePublicResponseAndStandaloneStatus(t *testing.T) {
	reason := []byte("Réussi\tcomme prévu  ")
	message, err := sip.NewResponse(200, reason)
	if err != nil {
		t.Fatal(err)
	}
	clear(reason)
	if message.IsRequest() || message.Method().Kind() != sip.MethodInvalid || message.RequestURI() != nil ||
		message.StatusCode() != 200 || string(message.ReasonPhrase()) != "Réussi\tcomme prévu  " {
		t.Fatal("constructed response lost its status or independent reason")
	}
	cloned, err := message.Clone()
	if err != nil {
		t.Fatal(err)
	}
	reasonView := cloned.ReasonPhrase()
	if string(reasonView) != "Réussi\tcomme prévu  " || cap(reasonView) != len(reasonView) {
		t.Fatalf("cloned reason view = %q with capacity %d", reasonView, cap(reasonView))
	}
	requireMessageWire(t, message, "SIP/2.0 200 Réussi\tcomme prévu  \r\nContent-Length: 0\r\n\r\n")

	empty, err := sip.NewResponse(699, nil)
	if err != nil || len(empty.ReasonPhrase()) != 0 {
		t.Fatalf("empty reason rejected or replaced with a default: %v", err)
	}
	requireMessageWire(t, empty, "SIP/2.0 699 \r\nContent-Length: 0\r\n\r\n")
	for _, code := range []int{99, 700} {
		if got, err := sip.NewResponse(code, nil); got != nil || err == nil {
			t.Errorf("NewResponse(%d) = %v, %v", code, got, err)
		}
	}
	if got, err := sip.NewResponse(200, []byte("OK\r\nX-Extra: value")); got != nil || err == nil {
		t.Error("accepted a multiline response reason")
	}

	for _, suffix := range []string{"", "\r\n"} {
		const line = "Sip/2.0 200 \t Accepted here  "
		input := []byte("!" + line + suffix + "?")
		end := len(input) - 1
		status, reason, err := sip.ParseStatusLine(input[1:end:end])
		if err != nil || status != 200 || string(reason) != "Accepted here  " || cap(reason) != len(reason) ||
			string(input) != "!"+line+suffix+"?" {
			t.Fatalf("ParseStatusLine = (%d, %q, %v), input %q", status, reason, err, input)
		}
	}
	for _, line := range []string{"SIP/2.0 abc Unavailable", "SIP/3.0 200 OK", "SIP/2.0 200 OK\r\n\r\n"} {
		if _, _, err := sip.ParseStatusLine([]byte(line)); err == nil {
			t.Errorf("accepted status line %q", line)
		}
	}
	if sip.DefaultReasonPhrase(200) != "OK" || sip.DefaultReasonPhrase(699) == "" {
		t.Error("default status reason lookup lost its mapped or fallback value")
	}
}

func TestMessagePublicHeaderLookupEditsAndOwnership(t *testing.T) {
	const wire = "OPTIONS sip:alice@example.net SIP/2.0\r\n" +
		"X-Color: blue, white \t\r\nl: 0\r\nx-color: amber\r\nEmpty:\r\n\r\n"
	source := []byte(wire)
	var p sip.Parser
	var editedScratch, siblingScratch sip.Scratch
	edited, err := p.Parse(source, &editedScratch)
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := p.Parse(source, &siblingScratch)
	if err != nil {
		t.Fatal(err)
	}
	if edited.HeaderCount() != 4 {
		t.Fatalf("HeaderCount = %d", edited.HeaderCount())
	}
	if h, ok := edited.HeaderAt(3); !ok || string(h.Name()) != "Empty" || len(h.Value()) != 0 {
		t.Fatalf("empty row = %q: %q, present %t", h.Name(), h.Value(), ok)
	}
	for _, request := range []publicHeaderLookup{
		headerTypeLookup(edited, sip.HeaderGeneric, 0, 0, "blue, white \t"),
		headerTypeLookup(edited, sip.HeaderGeneric, 1, 2, "amber"),
		headerTypeLookup(edited, sip.HeaderContentLength, 1, 1, "0"),
		headerTypeLookup(edited, sip.HeaderContentLength, 2, -1, ""),
		headerNameLookup(edited, "X-COLOR", "", 0, 0, "blue, white \t"),
		headerNameLookup(edited, "X-Missing", "X-COLOR", 2, 2, "amber"),
		headerNameLookup(edited, "Content-Length", "", 0, 1, "0"),
		headerNameLookup(edited, "L", "", 0, -1, ""),
	} {
		if request.found != (request.want >= 0) || (request.found && (request.gotIndex != request.want || string(request.got.Value()) != request.value)) {
			t.Errorf("lookup = %d, %q, %t; want %d, %q", request.gotIndex, request.got.Value(), request.found, request.want, request.value)
		}
	}
	for _, index := range []int{-1, edited.HeaderCount()} {
		if _, ok := edited.HeaderAt(index); ok {
			t.Errorf("HeaderAt(%d) found a row", index)
		}
		if _, _, ok := edited.FindHeaderByType(sip.HeaderGeneric, index); ok {
			t.Errorf("FindHeaderByType at %d found a row", index)
		}
	}

	name := []byte("X-Edited")
	value := []byte("updated")
	borrowed, err := sip.BorrowGenericHeader(name, value)
	if err != nil {
		t.Fatal(err)
	}
	if err := edited.ReplaceHeader(2, borrowed); err != nil {
		t.Fatal(err)
	}
	if err := edited.AppendHeader(borrowed); err != nil {
		t.Fatal(err)
	}
	clear(name)
	clear(value)

	if err := edited.ReplaceHeader(5, sip.Header{}); err == nil {
		t.Error("replace outside header list succeeded")
	}
	if err := edited.AppendHeader(sip.Header{}); err == nil {
		t.Error("append invalid header succeeded")
	}
	removed, found, err := edited.RemoveHeaderByType(sip.HeaderGeneric, 1)
	if err != nil || !found || string(removed.Name()) != "X-Edited" || string(removed.Value()) != "updated" {
		t.Fatalf("RemoveHeaderByType = %q: %q, %t, %v", removed.Name(), removed.Value(), found, err)
	}
	if _, found, err := edited.RemoveHeaderByType(sip.HeaderContentType, 0); err != nil || found {
		t.Fatalf("removing absent type = %t, %v", found, err)
	}

	const editedWire = "OPTIONS sip:alice@example.net SIP/2.0\r\n" +
		"X-Color: blue, white \t\r\nl: 0\r\nEmpty: \r\nX-Edited: updated\r\n\r\n"
	requireMessageWire(t, edited, editedWire)
	first, ok := sibling.HeaderAt(0)
	if !ok || string(first.Value()) != "blue, white \t" || sibling.HeaderCount() != 4 || string(source) != wire {
		t.Fatal("editing one parse changed the sibling or shared source")
	}
}

type publicHeaderLookup struct {
	gotIndex int
	got      sip.Header
	found    bool
	want     int
	value    string
}

func headerTypeLookup(m *sip.Message, kind sip.HeaderType, start, want int, value string) publicHeaderLookup {
	i, h, found := m.FindHeaderByType(kind, start)
	return publicHeaderLookup{i, h, found, want, value}
}

func headerNameLookup(m *sip.Message, primary, alternate string, start, want int, value string) publicHeaderLookup {
	i, h, found := m.FindHeaderByName([]byte(primary), []byte(alternate), start)
	return publicHeaderLookup{i, h, found, want, value}
}

func TestMessagePublicStandaloneHeaderFactories(t *testing.T) {
	const line = " \tfirst, second\r\n"
	source := []byte("!" + line + "X-Other: later\r\n?")
	h, consumed, err := sip.ParseHeaderValue([]byte("X-Marker"), source[1:len(source)-1])
	if err != nil || consumed != len(line) || h.Type() != sip.HeaderGeneric ||
		string(h.Name()) != "X-Marker" || string(h.Value()) != "first, second" ||
		cap(h.Value()) != len(h.Value()) || string(source) != "!"+line+"X-Other: later\r\n?" {
		t.Fatalf("ParseHeaderValue = (%q: %q, %d, %v)", h.Name(), h.Value(), consumed, err)
	}

	name := []byte("X-Text")
	value := []byte("réussi")
	owned, err := sip.NewGenericHeader(name, value)
	if err != nil {
		t.Fatal(err)
	}
	borrow, err := sip.BorrowGenericHeader(name, value)
	if err != nil {
		t.Fatal(err)
	}
	shallow := borrow
	view := shallow.Value()
	if len(view) != len(value) || cap(view) != len(value) || &view[0] != &value[0] || &shallow.Name()[0] != &name[0] {
		t.Fatal("borrowed generic header does not refer to the supplied counted bytes")
	}
	deep := borrow.Clone()
	clear(name)
	clear(value)
	for _, h := range []sip.Header{owned, deep} {
		if string(h.Name()) != "X-Text" || string(h.Value()) != "réussi" || h.Type() != sip.HeaderGeneric {
			t.Fatalf("independent row = %q: %q", h.Name(), h.Value())
		}
	}
	numeric, err := sip.NewGenericUintHeader([]byte("X-Counter"), math.MaxUint64)
	if err != nil || numeric.Type() != sip.HeaderGeneric || string(numeric.Value()) != "18446744073709551615" {
		t.Fatalf("numeric row = %q: %q, %v", numeric.Name(), numeric.Value(), err)
	}
	items := [][]byte{[]byte("first"), []byte("second")}
	list, err := sip.NewGenericListHeader([]byte("X-List"), items)
	if err != nil {
		t.Fatal(err)
	}
	clear(items[0])
	clear(items[1])
	if list.Type() != sip.HeaderGeneric || string(list.Value()) != "first, second" {
		t.Fatalf("list row = %q: %q", list.Name(), list.Value())
	}
	for _, tt := range []struct{ name, value string }{
		{"", "valid"}, {"Bad Name", "value"}, {"Valid", "first\r\n second"},
	} {
		if _, err := sip.NewGenericHeader([]byte(tt.name), []byte(tt.value)); err == nil {
			t.Errorf("accepted invalid direct row %q: %q", tt.name, tt.value)
		}
	}
}

func TestMessagePublicDiagnosticsAndScratch(t *testing.T) {
	var diagnostics []*sip.ParseError
	p := sip.NewParser(sip.ParserOptions{Diagnostic: func(got *sip.ParseError) {
		diagnostics = append(diagnostics, got)
	}})
	var scratch sip.Scratch
	const request = "OPTIONS sip:alice@example.net SIP/2.0\r\n" +
		"X-Note: first\r\n\tsecond\r\nX-Broken: bad\x00value\r\nMissing-Colon value\r\nX-After: retained\r\n\r\n"
	input := []byte(request)
	message, err := p.Parse(input, &scratch)
	if err != nil || message == nil || message.HeaderCount() != 2 || len(diagnostics) != 2 {
		t.Fatalf("recovered parse = %v, %v; diagnostics %v", message, err, diagnostics)
	}
	for i, got := range diagnostics {
		if got.Kind != sip.ParseSyntax || got.Section != sip.ParseHeader || got.Line != 4+i || got.Cause == nil {
			t.Errorf("diagnostic %d = %+v", i, got)
		}
	}
	if diagnostics[0].Header != "X-Broken" {
		t.Errorf("first diagnostic header = %q", diagnostics[0].Header)
	}
	clone, err := message.Clone()
	if err != nil {
		t.Fatal(err)
	}
	clear(input)
	if _, err := p.Parse([]byte("SIP/2.0 200 Good\r\nX-Note: new\r\n\tvalue\r\n\r\n"), &scratch); err != nil {
		t.Fatal(err)
	}
	requireMessageWire(t, clone, "OPTIONS sip:alice@example.net SIP/2.0\r\n"+
		"X-Note: first second\r\nX-After: retained\r\nContent-Length: 0\r\n\r\n")
	if len(diagnostics) != 2 || diagnostics[0].Header != "X-Broken" {
		t.Fatal("reuse changed previously reported diagnostics")
	}

	for _, tt := range []struct {
		wire    string
		kind    sip.ParseErrorKind
		section sip.ParseSection
	}{
		{"OPTIONS sip:alice@example.net SIP/3.0\r\n\r\n", sip.ParseSyntax, sip.ParseRequestLine},
		{"SIP/2.0 099 Trying\r\n\r\n", sip.ParseInvalidValue, sip.ParseStatusLineSection},
	} {
		got, err := p.Parse([]byte(tt.wire), &scratch)
		var failure *sip.ParseError
		if got != nil || !errors.As(err, &failure) || failure.Kind != tt.kind || failure.Section != tt.section ||
			failure.Line != 1 || errors.Unwrap(failure) == nil {
			t.Fatalf("fatal parse = %v, %+v", got, failure)
		}
		d := diagnostics[len(diagnostics)-1]
		if d.Line != 1 || d.Kind != failure.Kind || d.Section != failure.Section {
			t.Fatalf("callback diagnostic = %+v, returned %+v", d, failure)
		}
	}
	if len(diagnostics) != 4 {
		t.Fatalf("got %d diagnostics total", len(diagnostics))
	}
}

func exampleMedia() sip.MediaType {
	return sip.MediaType{
		Type: []byte("application"), Subtype: []byte("octet-stream"),
		Parameters: []sip.MediaParameter{{Name: []byte("profile"), Value: []byte("sample")}},
	}
}

func requirePublicBody(t *testing.T, body *sip.Body, want string) {
	t.Helper()
	if body == nil || string(body.Bytes()) != want || cap(body.Bytes()) != len(want) {
		t.Fatalf("body = %v; want %q", body, want)
	}
	media := body.MediaType()
	if string(media.Type) != "application" || string(media.Subtype) != "octet-stream" ||
		len(media.Parameters) != 1 || string(media.Parameters[0].Name) != "profile" ||
		string(media.Parameters[0].Value) != "sample" {
		t.Fatalf("unexpected media description: %+v", media)
	}
}

func TestMessagePublicCountedBodyAndCopies(t *testing.T) {
	const wire = "SIP/2.0 200 Accepted here\r\nc: application/octet-stream;profile=sample\r\n\r\nA\x00B"
	src := []byte("!" + wire + "?")
	end := len(src) - 1
	var parser sip.Parser
	var scratch sip.Scratch
	message, err := parser.Parse(src[1:end:end], &scratch)
	if err != nil {
		t.Fatal(err)
	}
	body := message.Body()
	requirePublicBody(t, body, "A\x00B")
	clone, err := body.Clone()
	if err != nil || clone == body {
		t.Fatalf("Body.Clone = %v, %v", clone, err)
	}
	messageClone, err := message.Clone()
	if err != nil {
		t.Fatal(err)
	}
	clear(src[1:end])
	empty, err := parser.Parse([]byte("SIP/2.0 200 Good\r\nContent-Type: text/plain\r\nContent-Length: 0\r\n\r\n"), &scratch)
	if err != nil || empty.Body() != nil {
		t.Fatalf("zero-octet entity exposed a parsed body: %v, %v", empty, err)
	}
	if src[0] != '!' || src[end] != '?' {
		t.Fatal("parse changed adjacent bytes")
	}
	requirePublicBody(t, clone, "A\x00B")
	requirePublicBody(t, messageClone.Body(), "A\x00B")

	media := exampleMedia()
	content := []byte("A\x00B\x00")
	owned, err := sip.NewBody(media, content)
	if err != nil {
		t.Fatal(err)
	}
	clear(media.Type)
	clear(media.Subtype)
	clear(media.Parameters[0].Name)
	clear(media.Parameters[0].Value)
	clear(content)
	requirePublicBody(t, owned, "A\x00B\x00")
	snapshot := owned.MediaType()
	clear(snapshot.Type)
	clear(snapshot.Parameters[0].Value)
	requirePublicBody(t, owned, "A\x00B\x00")

	created, err := sip.NewResponse(200, []byte("Accepted here"))
	if err != nil {
		t.Fatal(err)
	}
	if err := created.SetBody(owned); err != nil {
		t.Fatal(err)
	}
	requireMessageWire(t, created, "SIP/2.0 200 Accepted here\r\n"+
		"Content-Type: application/octet-stream;profile=sample\r\nContent-Length: 4\r\n\r\nA\x00B\x00")
	zero, err := sip.NewBody(exampleMedia(), nil)
	if err != nil {
		t.Fatal(err)
	}
	requirePublicBody(t, zero, "")
	if err := created.SetBody(zero); err != nil {
		t.Fatal(err)
	}
	requirePublicBody(t, created.Body(), "")
	if err := created.SetBody(nil); err != nil || created.Body() != nil {
		t.Fatalf("clear body: %v", err)
	}
	requireMessageWire(t, created, "SIP/2.0 200 Accepted here\r\nContent-Length: 0\r\n\r\n")
}

func TestMessagePublicApplicationBodySizingWritingAndClone(t *testing.T) {
	var writes, duplicates int
	var app func(data []byte) sip.ApplicationBody
	app = func(data []byte) sip.ApplicationBody {
		return sip.ApplicationBody{
			Write: func(dst []byte) (int, error) {
				writes++
				if len(dst) != 7 || cap(dst) != len(dst) {
					t.Fatalf("writer got length %d, capacity %d", len(dst), cap(dst))
				}
				return copy(dst, data), nil
			},
			Duplicate: func() (sip.ApplicationBody, error) {
				duplicates++
				return app(bytes.Clone(data)), nil
			},
			MaxBytes: 7, HasMaxBytes: true,
		}
	}
	data := []byte("A\x00B")
	body, err := sip.NewApplicationBody(exampleMedia(), app(data))
	if err != nil {
		t.Fatal(err)
	}
	message := publicResponseWithBody(t, body)
	clone, err := message.Clone()
	if err != nil || clone == nil || duplicates != 1 || writes != 0 {
		t.Fatalf("clone %v, %v, duplicate calls %d, writer calls %d", clone, err, duplicates, writes)
	}
	clear(data)
	bound, err := clone.RequiredCapacity()
	if err != nil || writes != 0 {
		t.Fatalf("size = %d, %v, writer calls %d", bound, err, writes)
	}
	dst := make([]byte, bound+2)
	const guard = 0xb7
	dst[0], dst[len(dst)-1] = guard, guard
	n, err := clone.WriteToBuffer(dst[1 : len(dst)-1])
	want := "SIP/2.0 200 Good\r\nContent-Type: application/octet-stream;profile=sample\r\nContent-Length: 3\r\n\r\nA\x00B"
	if err != nil || n != len(want) || string(dst[1:n+1]) != want || writes != 1 ||
		dst[0] != guard || dst[len(dst)-1] != guard {
		t.Fatalf("write = %d, %v, calls %d, wire %q", n, err, writes, dst)
	}
}

func publicResponseWithBody(t *testing.T, body *sip.Body) *sip.Message {
	t.Helper()
	m, err := sip.NewResponse(200, []byte("Good"))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetBody(body); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMessagePublicApplicationBodyErrors(t *testing.T) {
	for _, tt := range []struct {
		name  string
		bound int
		known bool
		kind  sip.CapacityErrorKind
	}{
		{"unavailable", 0, false, sip.CapacitySizeUnavailable},
		{"overflow", math.MaxInt, true, sip.CapacityOverflow},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var writes int
			failed := errors.New("writer failure")
			body, err := sip.NewApplicationBody(exampleMedia(), sip.ApplicationBody{
				Write:    func([]byte) (int, error) { writes++; return 0, failed },
				MaxBytes: tt.bound, HasMaxBytes: tt.known,
			})
			if err != nil {
				t.Fatal(err)
			}
			m := publicResponseWithBody(t, body)
			var why *sip.CapacityError
			n, err := m.RequiredCapacity()
			if n != 0 || !errors.As(err, &why) || why.Kind != tt.kind || writes != 0 {
				t.Fatalf("RequiredCapacity = %d, %v, writer calls %d", n, err, writes)
			}
			if got, err := m.Clone(); got != nil || err == nil || writes != 0 {
				t.Fatalf("missing duplicate = %v, %v, writer calls %d", got, err, writes)
			}
			dst := make([]byte, 256)
			if n, err := m.WriteToBuffer(dst); n != 0 || !errors.Is(err, failed) || writes != 1 {
				t.Fatalf("writer failure = %d, %v, writer calls %d", n, err, writes)
			}
		})
	}
}
