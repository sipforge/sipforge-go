package sip_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func multipartMedia(subtype, boundary string) sip.MediaType {
	return sip.MediaType{
		Type: []byte("multipart"), Subtype: []byte(subtype),
		Parameters: []sip.MediaParameter{{Name: []byte("boundary"), Value: []byte(boundary)}},
	}
}

func multipartMediaParameter(t *testing.T, media sip.MediaType, name string) string {
	t.Helper()
	var value string
	count := 0
	for _, p := range media.Parameters {
		if bytes.EqualFold(p.Name, []byte(name)) {
			value = string(p.Value)
			count++
		}
	}
	if count != 1 {
		t.Fatalf("media parameter %q appeared %d times in %+v", name, count, media)
	}
	return value
}

func parseMultipartFixture(t *testing.T, src []byte, media sip.MediaType) *sip.Multipart {
	t.Helper()
	m, err := sip.ParseMultipart(src, media)
	if err != nil || m == nil {
		t.Fatalf("parse multipart returned %v, %v", m, err)
	}
	return m
}

func preparedMultipart(t *testing.T, boundary string) *sip.Multipart {
	t.Helper()
	m, err := sip.NewMultipart(sip.MediaType{}, []byte(boundary))
	if err != nil || m == nil {
		t.Fatalf("constructing multipart %q: %v", boundary, err)
	}
	return m
}

func multipartCountedBody(t *testing.T, major, subtype, payload string) *sip.Body {
	t.Helper()
	b, err := sip.NewBody(sip.MediaType{Type: []byte(major), Subtype: []byte(subtype)}, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func multipartPreparedPart(t *testing.T, body *sip.Body) *sip.MultipartPart {
	t.Helper()
	p := sip.NewMultipartPart()
	if p == nil || p.Body() != nil || p.HeaderCount() != 0 {
		t.Fatal("new multipart part should start unprepared")
	}
	if err := p.SetBody(body); err != nil {
		t.Fatal(err)
	}
	return p
}

func multipartGenericField(t *testing.T, name, value string) sip.Header {
	t.Helper()
	h, err := sip.NewGenericHeader([]byte(name), []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func requireMultipartPart(t *testing.T, m *sip.Multipart, index int) *sip.MultipartPart {
	t.Helper()
	p := m.PartAt(index)
	if p == nil {
		t.Fatalf("multipart part %d is missing", index)
	}
	return p
}

func requireMultipartPayload(t *testing.T, p *sip.MultipartPart, want string) {
	t.Helper()
	b := p.Body()
	if b == nil || string(b.Bytes()) != want || cap(b.Bytes()) != len(want) {
		t.Fatalf("part payload = %v; want %q within its counted span", b, want)
	}
}

func requireMultipartWire(t *testing.T, m *sip.Multipart, want string) {
	t.Helper()
	bound, err := m.RequiredCapacity()
	if err != nil || bound < len(want) {
		t.Fatalf("multipart capacity = %d, %v; want at least %d", bound, err, len(want))
	}
	const guard = 0xb7
	dst := bytes.Repeat([]byte{guard}, bound+2)
	n, err := m.WriteToBuffer(dst[1 : bound+1 : bound+1])
	if err != nil || n != len(want) || string(dst[1:n+1]) != want {
		t.Fatalf("multipart write = %d, %v, wire %q; want %q", n, err, dst, want)
	}
	if dst[0] != guard || dst[len(dst)-1] != guard {
		t.Fatal("multipart output touched the guards")
	}
}

func TestMultipartCountedRawFramingAndTypedParts(t *testing.T) {
	const boundary = "Az:7"
	h := routingHeader(t, "Content-Type", "MULTIPART/x-sample; profile=example; BOUNDARY=\"Az:7\"")
	media, ok := h.ContentType()
	if !ok {
		t.Fatal("failed to obtain a quoted boundary through SIP Content-Type")
	}
	const first = "--Az:7 \t\r\n" +
		"Content-Type: application/octet-stream;profile=sample\r\nContent-ID: <A@Example.test>\r\n\r\n"
	const binary = "A\x00\xff\r\ninline--Az:7\r\n"
	const second = "\r\n--Az:7\r\nContent-Transfer-Encoding: base64\r\nX-Flag: Keep\r\n\r\nQQ=="
	const third = "\r\n--Az:7\r\nContent-Type: application/octet-stream\r\n\r\n"
	const fourth = "\r\n--Az:7\r\nc: literal mime field\r\n\r\nlast"
	const entity = "preamble\r\n" + first + binary + second + third + fourth + "\r\n--Az:7--\t \r\nepilogue"
	src := []byte("!" + entity + "?")
	end := len(src) - 1
	m := parseMultipartFixture(t, src[1:end:end], media)
	raw := m.Raw()
	if len(raw) != len(entity) || cap(raw) != len(raw) || &raw[0] != &src[1] || !bytes.Equal(raw, []byte(entity)) {
		t.Fatalf("received raw view = %q; cap %d", raw, cap(raw))
	}
	if actual := m.MediaType(); string(actual.Type) != "MULTIPART" || string(actual.Subtype) != "x-sample" ||
		multipartMediaParameter(t, actual, "profile") != "example" {
		t.Fatal("received media descriptor did not retain its semantic values")
	}
	if b := m.Boundary(); string(b) != boundary || cap(b) != len(b) {
		t.Fatalf("semantic boundary = %q; cap %d", b, cap(b))
	}
	clear(media.Parameters[1].Value)
	if string(m.Boundary()) != boundary {
		t.Fatal("received metadata retained caller-owned parameter bytes")
	}
	if m.PartCount() != 4 || m.PartAt(-1) != nil || m.PartAt(4) != nil {
		t.Fatal("preamble or epilogue became a part, or an invalid index returned a part")
	}
	p := requireMultipartPart(t, m, 0)
	requireMultipartPayload(t, p, binary)
	expectedStart := 1 + len("preamble\r\n") + len(first)
	if view := p.Body().Bytes(); &view[0] != &src[expectedStart] {
		t.Fatal("ordinary binary payload should borrow input without a copy")
	}
	if p.HeaderCount() != 2 || string(p.MediaType().Type) != "application" || string(p.MediaType().Subtype) != "octet-stream" ||
		multipartMediaParameter(t, p.MediaType(), "profile") != "sample" {
		t.Fatal("typed binary part lost headers or media parameters")
	}
	for i, name := range []string{"Content-Type", "Content-ID"} {
		field, found := p.HeaderAt(i)
		if !found || string(field.WireName()) != name {
			t.Fatalf("received part header %d is %q", i, field.WireName())
		}
	}

	p = requireMultipartPart(t, m, 1)
	requireMultipartPayload(t, p, "QQ==")
	field, found := p.HeaderAt(0)
	if !found || string(field.Name()) != "Content-Transfer-Encoding" || string(field.Value()) != "base64" ||
		string(p.MediaType().Type) != "text" || string(p.MediaType().Subtype) != "plain" || p.HeaderCount() != 2 {
		t.Fatal("untyped part lost its effective default or transfer encoding field")
	}

	p = requireMultipartPart(t, m, 2)
	requireMultipartPayload(t, p, "")
	if string(p.MediaType().Subtype) != "octet-stream" || p.HeaderCount() != 1 {
		t.Fatal("explicitly typed empty part disappeared or lost metadata")
	}
	p = requireMultipartPart(t, m, 3)
	requireMultipartPayload(t, p, "last")
	field, found = p.HeaderAt(0)
	if !found || string(field.Name()) != "c" || field.Type() != sip.HeaderGeneric ||
		string(field.Value()) != "literal mime field" || string(p.MediaType().Subtype) != "plain" {
		t.Fatal("MIME part interpreted SIP compact header alias")
	}
	if err := p.SetBody(multipartCountedBody(t, "text", "plain", "replacement")); err == nil {
		t.Error("received part accepted a mutation")
	}
	if err := m.AppendPart(multipartPreparedPart(t, multipartCountedBody(t, "text", "plain", "new"))); err == nil {
		t.Error("received container accepted an append")
	}
	requireMultipartWire(t, m, entity)
	if string(src) != "!"+entity+"?" {
		t.Fatal("counted parser or writer modified input or a guard")
	}
}

func TestMultipartConventionalPartsMatchNextRawPart(t *testing.T) {
	const boundary = "oracle-7"
	const body = "preamble\r\n--oracle-7\r\n" +
		"Content-Type: application/octet-stream\r\nContent-ID: <one@example.test>\r\n\r\nZ\x00\xe9\r\n" +
		"\r\n--oracle-7\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nA=42\r\n--oracle-7--\r\n"
	m := parseMultipartFixture(t, []byte(body), multipartMedia("mixed", boundary))
	reader := multipart.NewReader(strings.NewReader(body), boundary)
	for index := 0; ; index++ {
		ref, err := reader.NextRawPart()
		if errors.Is(err, io.EOF) {
			if index != m.PartCount() {
				t.Fatalf("NextRawPart returned %d parts; implementation returned %d", index, m.PartCount())
			}
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		payload, err := io.ReadAll(ref)
		if err != nil {
			t.Fatal(err)
		}
		ours := requireMultipartPart(t, m, index)
		requireMultipartPayload(t, ours, string(payload))
		for _, name := range []string{"Content-Type", "Content-ID", "Content-Transfer-Encoding"} {
			var value string
			for i := 0; i < ours.HeaderCount(); i++ {
				h, _ := ours.HeaderAt(i)
				if strings.EqualFold(name, string(h.Name())) {
					value = string(h.Value())
				}
			}
			if value != ref.Header.Get(name) {
				t.Errorf("part %d %s = %q; reference %q", index, name, value, ref.Header.Get(name))
			}
		}
	}
}

func TestMultipartBoundaryCountAndDefaultMedia(t *testing.T) {
	const empty = "--Ab\r\n\r\n\r\n--Ab--"
	for _, tt := range []struct {
		subtype, major, minor string
	}{
		{"mixed", "text", "plain"}, {"digest", "message", "rfc822"},
	} {
		src := []byte(empty)
		m := parseMultipartFixture(t, src[:len(src):len(src)], multipartMedia(tt.subtype, "Ab"))
		part := requireMultipartPart(t, m, 0)
		media := part.MediaType()
		if m.PartCount() != 1 || string(media.Type) != tt.major || string(media.Subtype) != tt.minor || part.HeaderCount() != 0 {
			t.Fatalf("effective %s default = %+v, %d physical headers", tt.subtype, media, part.HeaderCount())
		}
		requireMultipartPayload(t, part, "")
		requireMultipartWire(t, m, empty)
	}

	for _, tt := range []struct{ name, boundary, src string }{
		{"case mismatch", "Ab", "--ab\r\n\r\nA\r\n--ab--\r\n"},
		{"not a marker suffix", "Ab", "--Ab-not\r\n\r\nA\r\n--Ab-not--\r\n"},
		{"opening missing CRLF", "Ab", "--Ab"},
		{"missing close", "Ab", "--Ab\r\n\r\nA"},
		{"closing only", "Ab", "--Ab--"},
		{"wrong ending case", "Ab", "--Ab\r\n\r\nA\r\n--ab--"},
		{"missing boundary", "", empty},
		{"too long", strings.Repeat("x", 71), empty},
		{"trailing boundary space", "Ab ", empty},
		{"non-ASCII boundary", "Aé", empty},
		{"disallowed punctuation", "Ab@", empty},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := []byte(tt.src)
			if m, err := sip.ParseMultipart(src, multipartMedia("mixed", tt.boundary)); err == nil || m != nil || string(src) != tt.src {
				t.Fatalf("invalid counted body returned %v, %v; input %q", m, err, src)
			}
		})
	}
}

func TestMultipartPaddedClosingAtExactCountedEnd(t *testing.T) {
	const entity = "--Bound\r\n\r\nvalue\r\n--Bound-- \t "
	storage := []byte("!" + entity + "?")
	end := len(storage) - 1
	for _, counted := range [][]byte{storage[1:end], storage[1:end:end]} {
		m := parseMultipartFixture(t, counted, multipartMedia("mixed", "Bound"))
		requireMultipartPayload(t, requireMultipartPart(t, m, 0), "value")
		requireMultipartWire(t, m, entity)
	}
	if string(storage) != "!"+entity+"?" {
		t.Fatal("counted padded closing changed input or guard bytes")
	}
}

func TestMultipartMIMEFieldNameAndFoldedQuotedValue(t *testing.T) {
	const fieldName = "X-Foo#1"
	const source = "--Field\r\n" + fieldName + ": MIME token\r\n\r\nold\r\n--Field--"
	m := parseMultipartFixture(t, []byte(source), multipartMedia("mixed", "Field"))
	header, ok := requireMultipartPart(t, m, 0).HeaderAt(0)
	if !ok || string(header.WireName()) != fieldName || string(header.Value()) != "MIME token" {
		t.Fatalf("received MIME token field = %q: %q, present %t", header.WireName(), header.Value(), ok)
	}
	copyTo := preparedMultipart(t, "New")
	part := multipartPreparedPart(t, multipartCountedBody(t, "", "", "new"))
	if err := part.AppendHeader(header); err != nil {
		t.Fatal(err)
	}
	if err := copyTo.AppendPart(part); err != nil {
		t.Fatal(err)
	}
	requireMultipartWire(t, copyTo, "--New\r\n"+fieldName+": MIME token\r\n\r\nnew\r\n--New--\r\n")

	const odd = "--Field\r\nContent-Type: text/plain;note=\"a\\\r\n\tb\"\r\n\r\nvalue\r\n--Field--"
	if got, err := sip.ParseMultipart([]byte(odd), multipartMedia("mixed", "Field")); got != nil || err == nil {
		t.Fatalf("MIME Content-Type accepted an escaped CRLF: %v, %v", got, err)
	}
}

func TestMultipartGeneratedMediaRejectsNonASCIIParameter(t *testing.T) {
	media := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain"),
		Parameters: []sip.MediaParameter{{Name: []byte("note"), Value: []byte("café")}}}
	body, err := sip.NewBody(media, []byte("text"))
	if err != nil {
		t.Fatalf("SIP body media should allow the UTF-8 parameter: %v", err)
	}
	m := preparedMultipart(t, "MIME")
	if err := m.AppendPart(multipartPreparedPart(t, body)); err != nil {
		t.Fatal(err)
	}
	if bound, err := m.RequiredCapacity(); bound != 0 || err == nil {
		t.Errorf("sized invalid generated MIME media: %d, %v", bound, err)
	}
	if n, err := m.WriteToBuffer(make([]byte, 4096)); n != 0 || err == nil {
		t.Errorf("wrote invalid generated MIME media: %d, %v", n, err)
	}
}

func TestMultipartRetainsMIMEOnlyContentTypeTokens(t *testing.T) {
	const mediaValue = "application/lab#1;profile=ab#1"
	const input = "--Source\r\nContent-Type: " + mediaValue + "\r\n\r\nabc\r\n--Source--"
	src := []byte(input)
	parsed := parseMultipartFixture(t, src, multipartMedia("mixed", "Source"))
	received := requireMultipartPart(t, parsed, 0)
	if media := received.MediaType(); string(media.Type) != "application" || string(media.Subtype) != "lab#1" ||
		multipartMediaParameter(t, media, "profile") != "ab#1" {
		t.Fatal("MIME Content-Type was interpreted with narrower SIP token syntax")
	}
	explicit, err := received.Clone()
	if err != nil {
		t.Fatal(err)
	}
	generated := multipartPreparedPart(t, received.Body())
	clear(src)
	rebuilt := preparedMultipart(t, "Rebuilt")
	for _, p := range []*sip.MultipartPart{explicit, generated} {
		if err := rebuilt.AppendPart(p); err != nil {
			t.Fatal(err)
		}
	}
	const want = "--Rebuilt\r\nContent-Type: " + mediaValue + "\r\n\r\nabc\r\n" +
		"--Rebuilt\r\nContent-Type: " + mediaValue + "\r\nContent-Length: 3\r\n\r\nabc\r\n--Rebuilt--\r\n"
	requireMultipartWire(t, rebuilt, want)
}

func TestMultipartNestedReceivedAndSIPBodyViews(t *testing.T) {
	const inner = "--Inner\r\nContent-Type: text/plain\r\n\r\nHello\r\n--Inner--"
	const entity = "--Outer\r\nContent-Type: multipart/alternative;boundary=Inner\r\n\r\n" + inner + "\r\n--Outer--"
	wire := fmt.Sprintf("%sContent-Type: multipart/mixed;boundary=Outer\r\nContent-Length: %d\r\n\r\n%s", frameTestStart, len(entity), entity)
	src := []byte(wire)
	m, err := sip.Parse(src)
	if err != nil || m.Body() == nil {
		t.Fatalf("outer SIP body parse: %v", err)
	}
	sipView, err := m.Body().Multipart()
	if err != nil || sipView == nil || sipView.PartCount() != 1 {
		t.Fatalf("nested SIP multipart representation = %v, %v", sipView, err)
	}
	if raw := sipView.Raw(); &raw[0] != &src[len(src)-len(entity)] || string(raw) != entity {
		t.Fatal("SIP multipart raw view does not borrow the selected body extent")
	}
	part := requireMultipartPart(t, sipView, 0)
	requireMultipartPayload(t, part, inner)
	media := part.MediaType()
	if string(media.Type) != "multipart" || string(media.Subtype) != "alternative" ||
		multipartMediaParameter(t, media, "boundary") != "Inner" {
		t.Fatal("nested entity lost its received media descriptor")
	}
	child, err := part.Body().Multipart()
	if err != nil || child == nil || child.PartCount() != 1 || string(child.Raw()) != inner {
		t.Fatalf("on-demand nested parse = %v, %v", child, err)
	}
	plain := requireMultipartPart(t, child, 0)
	requireMultipartPayload(t, plain, "Hello")
	if view, err := plain.Body().Multipart(); err != nil || view != nil {
		t.Fatalf("plain body returned multipart value %v, %v", view, err)
	}
	requireMessageWire(t, m, wire)
	if string(src) != wire {
		t.Fatal("SIP multipart inspection or serialization modified caller input")
	}

	const malformed = "--Outer\r\nContent-Type: multipart/mixed;boundary=Missing\r\n\r\nopaque inner data\r\n--Outer--"
	lazy := parseMultipartFixture(t, []byte(malformed), multipartMedia("mixed", "Outer"))
	childPart := requireMultipartPart(t, lazy, 0)
	requireMultipartPayload(t, childPart, "opaque inner data")
	if view, err := childPart.Body().Multipart(); view != nil || err == nil {
		t.Fatalf("malformed nested framing returned %v, %v", view, err)
	}
}

func TestMultipartConstructorOwnershipAndAppendIdentity(t *testing.T) {
	generated, err := sip.NewMultipart(sip.MediaType{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The generated boundary is checked semantically; its exact spelling is not prescribed.
	media := generated.MediaType()
	boundary := string(generated.Boundary())
	if string(media.Type) != "multipart" || string(media.Subtype) != "mixed" || boundary == "" ||
		multipartMediaParameter(t, media, "boundary") != boundary {
		t.Fatalf("default multipart media or boundary was lost: %+v; %q", media, boundary)
	}
	supplied := multipartMedia("alternative", "Old7")
	supplied.Parameters = append(supplied.Parameters, sip.MediaParameter{Name: []byte("profile"), Value: []byte("sample")})
	overridden, err := sip.NewMultipart(supplied, nil)
	if err != nil {
		t.Fatal(err)
	}
	boundary = string(overridden.Boundary())
	if boundary == "" || boundary == "Old7" || multipartMediaParameter(t, overridden.MediaType(), "boundary") != boundary ||
		string(overridden.MediaType().Subtype) != "alternative" {
		t.Fatalf("omitted boundary did not supersede a descriptor boundary: %q", boundary)
	}

	selected := []byte("Mix7")
	m, err := sip.NewMultipart(supplied, selected)
	if err != nil {
		t.Fatal(err)
	}
	clear(selected)
	clear(supplied.Type)
	clear(supplied.Subtype)
	for _, p := range supplied.Parameters {
		clear(p.Name)
		clear(p.Value)
	}
	media = m.MediaType()
	if string(media.Type) != "multipart" || string(media.Subtype) != "alternative" ||
		string(m.Boundary()) != "Mix7" || multipartMediaParameter(t, media, "boundary") != "Mix7" ||
		multipartMediaParameter(t, media, "profile") != "sample" {
		t.Fatal("constructed media depended on supplied mutable input")
	}
	if m.PartCount() != 0 || m.PartAt(0) != nil || len(m.Raw()) != 0 {
		t.Fatal("new container should have no received bytes or parts")
	}

	first := multipartPreparedPart(t, multipartCountedBody(t, "text", "plain", "first"))
	second := multipartPreparedPart(t, multipartCountedBody(t, "text", "plain", "second"))
	if err := first.AppendHeader(multipartGenericField(t, "Content-ID", "<one@example.test>")); err != nil {
		t.Fatal(err)
	}
	for i, part := range []*sip.MultipartPart{first, second} {
		if err := m.AppendPart(part); err != nil {
			t.Fatal(err)
		}
		if m.PartAt(i) != part {
			t.Fatalf("append did not retain immediate part identity at %d", i)
		}
	}
	if m.PartCount() != 2 || m.PartAt(2) != nil || len(m.Raw()) != 0 || string(m.Boundary()) != "Mix7" {
		t.Fatal("append changed construction metadata or traversal boundary")
	}
	id, ok := first.HeaderAt(0)
	if !ok || string(id.Name()) != "Content-ID" || string(id.Value()) != "<one@example.test>" {
		t.Fatal("append discarded a prepared header")
	}
	requireMultipartPayload(t, first, "first")
}

func TestMultipartLookupImmediateOrderAndCID(t *testing.T) {
	m := preparedMultipart(t, "Lookup")
	prepare := func(profile, id, payload string) *sip.MultipartPart {
		t.Helper()
		media := sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream"),
			Parameters: []sip.MediaParameter{{Name: []byte("profile"), Value: []byte(profile)}}}
		body, err := sip.NewBody(media, []byte(payload))
		if err != nil {
			t.Fatal(err)
		}
		part := multipartPreparedPart(t, body)
		for _, h := range []sip.Header{
			multipartGenericField(t, "Content-ID", id), multipartGenericField(t, "X-Example", "Sample Value"),
		} {
			if err := part.AppendHeader(h); err != nil {
				t.Fatal(err)
			}
		}
		return part
	}
	a := prepare("first", "<Part@example.test>", "one")
	b := prepare("second", "<part/one+two@example.test>", "two")
	hidden := prepare("inner", "<hidden@example.test>", "three")
	child := preparedMultipart(t, "Child")
	if err := child.AppendPart(hidden); err != nil {
		t.Fatal(err)
	}
	wrapped := multipartPreparedPart(t, child.Body())
	for _, part := range []*sip.MultipartPart{a, b, wrapped} {
		if err := m.AppendPart(part); err != nil {
			t.Fatal(err)
		}
	}
	query := sip.MediaType{Type: []byte("APPLICATION"), Subtype: []byte("OCTET-STREAM"),
		Parameters: []sip.MediaParameter{{Name: []byte("profile"), Value: []byte("not-a-filter")}}}
	if m.FindPartByMediaType(query, nil) != a || m.FindPartByMediaType(query, a) != b ||
		m.FindPartByMediaType(query, b) != nil || m.FindPartByMediaType(query, hidden) != nil {
		t.Fatal("media search did not honor immediate order and starting position")
	}
	query.Subtype = []byte("*")
	if m.FindPartByMediaType(query, nil) != nil {
		t.Fatal("wildcard media query matched a concrete subtype")
	}
	name, value := []byte("x-example"), []byte("Sample Value")
	probe := multipartGenericField(t, string(name), string(value))
	if m.FindPartByHeader(name, value, nil) != a || m.FindPartByHeaderValue(probe, a) != b ||
		m.FindPartByHeader(name, value, b) != nil || m.FindPartByHeaderValue(probe, hidden) != nil {
		t.Fatal("header search did not respect immediate order and search origin")
	}
	for _, different := range []string{"sample Value", "Sample"} {
		if m.FindPartByHeader(name, []byte(different), nil) != nil {
			t.Fatalf("header search matched a partial or case-mismatched value %q", different)
		}
	}
	for _, cid := range []string{"Part@example.test", "<Part@example.test>", "cid:Part@example.test", "<cid:Part@example.test>"} {
		if m.FindPartByContentID([]byte(cid), nil) != a {
			t.Fatalf("CID string %q did not resolve", cid)
		}
	}
	const escaped = "cid:part%2Fone+two@example.test"
	if m.FindPartByCID(publicURI(t, []byte(escaped)), a) != b ||
		m.FindPartByContentID([]byte("<"+escaped+">"), a) != b ||
		m.FindPartByContentID([]byte(escaped), b) != nil {
		t.Fatal("escaped CID did not resolve its precise counted identifier or starting position")
	}
	for _, absent := range []string{"cid:part@example.test", "CID:Part@example.test", "cid:hidden@example.test", "cid:bad%XZ"} {
		if m.FindPartByContentID([]byte(absent), nil) != nil {
			t.Fatalf("CID query %q matched despite wrong form, case, or nesting", absent)
		}
	}
	if m.FindPartByCID(publicURI(t, []byte("sip:Part@example.test")), nil) != nil || m.FindPartByContentID([]byte("Part@example.test"), hidden) != nil {
		t.Fatal("non-CID URI or foreign starting part was accepted")
	}
}

func TestMultipartLookupHeaderValueUsesLiteralWireName(t *testing.T) {
	m := preparedMultipart(t, "Lookup")
	part := multipartPreparedPart(t, multipartCountedBody(t, "", "", "plain"))
	compact := routingHeader(t, "c", "text/plain")
	if string(compact.Name()) != "Content-Type" || string(compact.WireName()) != "c" {
		t.Fatal("lookup fixture must use a typed SIP header with its original alias")
	}
	if err := part.AppendHeader(compact); err != nil {
		t.Fatal(err)
	}
	if err := m.AppendPart(part); err != nil {
		t.Fatal(err)
	}
	if byValue := m.FindPartByHeaderValue(compact, nil); byValue != part ||
		m.FindPartByHeader([]byte("C"), []byte("text/plain"), nil) != part ||
		m.FindPartByHeader([]byte("Content-Type"), []byte("text/plain"), nil) != nil {
		t.Fatal("MIME header object lookup substituted a canonical SIP name for its literal MIME name")
	}
}

func TestMultipartWritePartMetadataAndSIPEnvelope(t *testing.T) {
	m := preparedMultipart(t, "Mix7")
	const binary = "A\x00B"
	for _, tt := range []struct {
		payload string
		typed   bool
		fields  [][2]string
	}{
		{binary, true, [][2]string{{"Content-ID", "<binary@example.test>"}}},
		{"two", true, [][2]string{{"Content-Type", "application/octet-stream"}, {"Content-Length", "003"}}},
		{"same", true, [][2]string{{"Content-Type", "application/octet-stream"}}},
		{"plain", false, [][2]string{{"X-Plain", "Marker"}, {"l", "99"}}},
	} {
		var media sip.MediaType
		if tt.typed {
			media = sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}
		}
		b, err := sip.NewBody(media, []byte(tt.payload))
		if err != nil {
			t.Fatal(err)
		}
		p := multipartPreparedPart(t, b)
		for _, field := range tt.fields {
			if err := p.AppendHeader(multipartGenericField(t, field[0], field[1])); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.AppendPart(p); err != nil {
			t.Fatal(err)
		}
	}
	const expected = "--Mix7\r\nContent-ID: <binary@example.test>\r\n" +
		"Content-Type: application/octet-stream\r\nContent-Length: 3\r\n\r\nA\x00B\r\n--Mix7\r\n" +
		"Content-Type: application/octet-stream\r\nContent-Length: 003\r\n\r\ntwo\r\n--Mix7\r\n" +
		"Content-Type: application/octet-stream\r\n\r\nsame\r\n--Mix7\r\n" +
		"X-Plain: Marker\r\nl: 99\r\n\r\nplain\r\n--Mix7--\r\n"
	requireMultipartWire(t, m, expected)
	if n, err := m.WriteToBuffer(make([]byte, len(expected)-1)); n != 0 || !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("short multipart write = %d, %v", n, err)
	}
	requireMultipartWire(t, m, expected)
	mInSIP := publicResponseWithBody(t, m.Body())
	const responsePrefix = "SIP/2.0 200 Good\r\nContent-Type: multipart/mixed;boundary=Mix7\r\n"
	want := fmt.Sprintf("%sContent-Length: %d\r\n\r\n%s", responsePrefix, len(expected), expected)
	requireMessageWire(t, mInSIP, want)
	parsed, err := sip.Parse([]byte(want))
	if err != nil || parsed.Body() == nil {
		t.Fatalf("reparse generated SIP message: %v", err)
	}
	parsedMIME, err := parsed.Body().Multipart()
	if err != nil || parsedMIME == nil || parsedMIME.PartCount() != 4 || string(parsedMIME.Raw()) != expected {
		t.Fatalf("generated SIP MIME differs from standalone: %v, %v", parsedMIME, err)
	}
	requireMultipartPayload(t, requireMultipartPart(t, parsedMIME, 0), binary)
}

func TestMultipartNestedWritesAndBoundaryCollisions(t *testing.T) {
	inner := preparedMultipart(t, "Inner")
	if err := inner.AppendPart(multipartPreparedPart(t, multipartCountedBody(t, "", "", "inside"))); err != nil {
		t.Fatal(err)
	}
	const serializedInner = "--Inner\r\n\r\ninside\r\n--Inner--\r\n"
	requireMultipartWire(t, inner, serializedInner)
	outer := preparedMultipart(t, "Outer")
	nested := multipartPreparedPart(t, inner.Body())
	if err := outer.AppendPart(nested); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("--Outer\r\nContent-Type: multipart/mixed;boundary=Inner\r\nContent-Length: %d\r\n\r\n%s\r\n--Outer--\r\n",
		len(serializedInner), serializedInner)
	requireMultipartWire(t, outer, want)
	reparsed := parseMultipartFixture(t, []byte(want), multipartMedia("mixed", "Outer"))
	if reparsed.PartCount() != 1 || outer.PartAt(0) != nested {
		t.Fatal("writing nested content changed outer immediate part identity or count")
	}
	requireMultipartPayload(t, requireMultipartPart(t, reparsed, 0), serializedInner)

	for _, boundary := range []string{"Outer", "Outer-child"} {
		risky := preparedMultipart(t, boundary)
		if err := risky.AppendPart(multipartPreparedPart(t, multipartCountedBody(t, "", "", "inside"))); err != nil {
			t.Fatal(err)
		}
		target := preparedMultipart(t, "Outer")
		if err := target.AppendPart(multipartPreparedPart(t, risky.Body())); err != nil {
			// A construction-time check is also sufficient to keep the graph off the wire.
			continue
		}
		if n, err := target.WriteToBuffer(make([]byte, 4096)); n != 0 || err == nil {
			t.Errorf("nested boundary %q collided with parent on wire: %d, %v", boundary, n, err)
		}
	}
	for _, line := range []string{"--Outer collision", "ok\r\n--Outer-like"} {
		target := preparedMultipart(t, "Outer")
		if err := target.AppendPart(multipartPreparedPart(t, multipartCountedBody(t, "", "", line))); err != nil {
			continue
		}
		if n, err := target.WriteToBuffer(make([]byte, 4096)); n != 0 || err == nil {
			t.Errorf("enclosing delimiter prefix at physical payload start emitted: %d, %v", n, err)
		}
	}
	inline := preparedMultipart(t, "Outer")
	if err := inline.AppendPart(multipartPreparedPart(t, multipartCountedBody(t, "", "", "data--Outer"))); err != nil {
		t.Fatal(err)
	}
	requireMultipartWire(t, inline, "--Outer\r\n\r\ndata--Outer\r\n--Outer--\r\n")
}

func TestMultipartNestedTransferEncodingDoesNotTransformFraming(t *testing.T) {
	inner := preparedMultipart(t, "Inner")
	if err := inner.AppendPart(multipartPreparedPart(t, multipartCountedBody(t, "", "", "inside"))); err != nil {
		t.Fatal(err)
	}
	const innerWire = "--Inner\r\n\r\ninside\r\n--Inner--\r\n"
	for _, coding := range []string{"7bit", "8bit", "binary", "base64"} {
		t.Run(coding, func(t *testing.T) {
			outer := preparedMultipart(t, "Outer")
			part := multipartPreparedPart(t, inner.Body())
			if err := part.AppendHeader(multipartGenericField(t, "Content-Transfer-Encoding", coding)); err != nil {
				t.Fatal(err)
			}
			if err := outer.AppendPart(part); err != nil {
				t.Fatal(err)
			}
			if coding == "base64" {
				if bound, err := outer.RequiredCapacity(); bound != 0 || err == nil {
					t.Errorf("sized nested multipart with nonidentity CTE: %d, %v", bound, err)
				}
				if n, err := outer.WriteToBuffer(make([]byte, 4096)); n != 0 || err == nil {
					t.Errorf("emitted nested multipart with nonidentity CTE: %d, %v", n, err)
				}
				return
			}
			want := fmt.Sprintf("--Outer\r\nContent-Transfer-Encoding: %s\r\nContent-Type: multipart/mixed;boundary=Inner\r\nContent-Length: %d\r\n\r\n%s\r\n--Outer--\r\n",
				coding, len(innerWire), innerWire)
			requireMultipartWire(t, outer, want)
		})
	}
	leaf := preparedMultipart(t, "Leaf")
	part := multipartPreparedPart(t, multipartCountedBody(t, "", "", "QQ=="))
	if err := part.AppendHeader(multipartGenericField(t, "Content-Transfer-Encoding", "base64")); err != nil {
		t.Fatal(err)
	}
	if err := leaf.AppendPart(part); err != nil {
		t.Fatal(err)
	}
	requireMultipartWire(t, leaf, "--Leaf\r\nContent-Transfer-Encoding: base64\r\n\r\nQQ==\r\n--Leaf--\r\n")
}

func TestMultipartDigestDefaultRejectsNonIdentityTransferEncoding(t *testing.T) {
	for _, coding := range []string{"7bit", "base64"} {
		t.Run(coding, func(t *testing.T) {
			digest, err := sip.NewMultipart(multipartMedia("digest", "Digest"), []byte("Digest"))
			if err != nil {
				t.Fatal(err)
			}
			part := multipartPreparedPart(t, multipartCountedBody(t, "", "", "digest payload"))
			if err := part.AppendHeader(multipartGenericField(t, "Content-Transfer-Encoding", coding)); err != nil {
				t.Fatal(err)
			}
			if err := digest.AppendPart(part); err != nil {
				t.Fatal(err)
			}
			if media := part.MediaType(); string(media.Type) != "message" || string(media.Subtype) != "rfc822" || part.HeaderCount() != 1 {
				t.Fatal("untyped digest part lost its effective message/rfc822 default")
			}
			if coding == "base64" {
				if bound, err := digest.RequiredCapacity(); bound != 0 || err == nil {
					t.Errorf("sized digest default with nonidentity CTE: %d, %v", bound, err)
				}
				if n, err := digest.WriteToBuffer(make([]byte, 4096)); n != 0 || err == nil {
					t.Errorf("emitted digest default with nonidentity CTE: %d, %v", n, err)
				}
				return
			}
			requireMultipartWire(t, digest, "--Digest\r\nContent-Transfer-Encoding: 7bit\r\n\r\ndigest payload\r\n--Digest--\r\n")
		})
	}
}

func TestMultipartPartAndContainerCopiesDetachAndKeepOrder(t *testing.T) {
	const input = "--Source\r\nContent-Type: application/octet-stream\r\nContent-ID: <A@example.test>\r\n\r\nA\x00B\r\n--Source--"
	src := []byte(input)
	received := parseMultipartFixture(t, src, multipartMedia("mixed", "Source"))
	receivedPart := requireMultipartPart(t, received, 0)
	detached, err := receivedPart.Clone()
	if err != nil || detached == nil || detached == receivedPart {
		t.Fatalf("part clone = %v, %v", detached, err)
	}
	stored := preparedMultipart(t, "Copy")
	if err := stored.AppendPart(detached); err != nil {
		t.Fatal(err)
	}
	fromBorrow := multipartPreparedPart(t, receivedPart.Body())
	clear(src)
	requireMultipartPayload(t, detached, "A\x00B")
	requireMultipartPayload(t, fromBorrow, "A\x00B")
	if stored.FindPartByContentID([]byte("A@example.test"), nil) != detached || string(detached.MediaType().Subtype) != "octet-stream" {
		t.Fatal("received part copy lost explicit MIME media or ID")
	}

	original := preparedMultipart(t, "Orig")
	first := multipartPreparedPart(t, multipartCountedBody(t, "text", "plain", "first"))
	second := multipartPreparedPart(t, multipartCountedBody(t, "application", "octet-stream", "B\x00"))
	if err := first.AppendHeader(multipartGenericField(t, "X-Original", "A")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*sip.MultipartPart{first, second} {
		if err := original.AppendPart(p); err != nil {
			t.Fatal(err)
		}
	}
	cloned, err := original.Clone()
	if err != nil || cloned == nil || cloned == original {
		t.Fatalf("constructed container clone = %v, %v", cloned, err)
	}
	if err := first.SetBody(multipartCountedBody(t, "text", "plain", "changed")); err != nil {
		t.Fatal(err)
	}
	if err := second.AppendHeader(multipartGenericField(t, "X-Later", "B")); err != nil {
		t.Fatal(err)
	}
	media := cloned.MediaType()
	if string(media.Subtype) != "mixed" || string(cloned.Boundary()) != "Orig" || cloned.PartCount() != 2 ||
		cloned.PartAt(0) == first || cloned.PartAt(1) == second {
		t.Fatal("cloned multipart identity, media, boundary or part order changed")
	}
	requireMultipartPayload(t, requireMultipartPart(t, cloned, 0), "first")
	requireMultipartPayload(t, requireMultipartPart(t, cloned, 1), "B\x00")
	if h, ok := cloned.PartAt(0).HeaderAt(0); !ok || string(h.Name()) != "X-Original" || string(h.Value()) != "A" || cloned.PartAt(1).HeaderCount() != 0 {
		t.Fatal("cloned ordered headers changed with original parts")
	}
}

func TestMultipartApplicationBodyDuplicationAndFailure(t *testing.T) {
	var writes, duplicates int
	var hooks func([]byte) sip.ApplicationBody
	hooks = func(data []byte) sip.ApplicationBody {
		return sip.ApplicationBody{
			Write: func(dst []byte) (int, error) {
				writes++
				if len(dst) > 8 || cap(dst) != len(dst) || len(dst) < len(data) {
					t.Fatalf("bound body got a %d-byte destination of capacity %d", len(dst), cap(dst))
				}
				return copy(dst, data), nil
			},
			Duplicate: func() (sip.ApplicationBody, error) {
				duplicates++
				return hooks(bytes.Clone(data)), nil
			},
			MaxBytes:    8,
			HasMaxBytes: true,
		}
	}
	payload := []byte("App\x00")
	media := sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}
	b, err := sip.NewApplicationBody(media, hooks(payload))
	if err != nil {
		t.Fatal(err)
	}
	original := preparedMultipart(t, "App")
	if err := original.AppendPart(multipartPreparedPart(t, b)); err != nil {
		t.Fatal(err)
	}
	copyOf, err := original.Clone()
	if err != nil || copyOf == nil || duplicates != 1 || writes != 0 {
		t.Fatalf("application multipart clone: %v, %v, duplicate calls %d, writes %d", copyOf, err, duplicates, writes)
	}
	clear(payload)
	bound, err := copyOf.RequiredCapacity()
	if err != nil || writes != 0 {
		t.Fatalf("application sizing: %d, %v, writer calls %d", bound, err, writes)
	}
	out := make([]byte, bound)
	n, err := copyOf.WriteToBuffer(out)
	const want = "--App\r\nContent-Type: application/octet-stream\r\nContent-Length: 4\r\n\r\nApp\x00\r\n--App--\r\n"
	if err != nil || n != len(want) || string(out[:n]) != want || writes != 1 {
		t.Fatalf("application output = %d, %v, calls %d, bytes %q", n, err, writes, out)
	}

	cause := errors.New("part writer failed")
	failing, err := sip.NewApplicationBody(media, sip.ApplicationBody{
		Write: func([]byte) (int, error) { return 0, cause }, MaxBytes: 3, HasMaxBytes: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	m := preparedMultipart(t, "Fail")
	if err := m.AppendPart(multipartPreparedPart(t, failing)); err != nil {
		t.Fatal(err)
	}
	if n, err := m.WriteToBuffer(make([]byte, 4096)); n != 0 || !errors.Is(err, cause) {
		t.Fatalf("application failure = %d, %v", n, err)
	}
	if copyOf, err := m.Clone(); copyOf != nil || err == nil {
		t.Fatalf("cloning application body without duplication hook: %v, %v", copyOf, err)
	}
}

func TestMultipartCloneMemoizesSharedNestedContainerAtSameDepth(t *testing.T) {
	var duplicates int
	var hooks func([]byte) sip.ApplicationBody
	hooks = func(data []byte) sip.ApplicationBody {
		return sip.ApplicationBody{
			Write: func(dst []byte) (int, error) { return copy(dst, data), nil },
			Duplicate: func() (sip.ApplicationBody, error) {
				duplicates++
				return hooks(bytes.Clone(data)), nil
			},
			HasMaxBytes: true,
			MaxBytes:    len(data),
		}
	}
	payload := []byte("A\x00B")
	leaf, err := sip.NewApplicationBody(sip.MediaType{}, hooks(payload))
	if err != nil {
		t.Fatal(err)
	}
	inner := preparedMultipart(t, "Shared")
	if err := inner.AppendPart(multipartPreparedPart(t, leaf)); err != nil {
		t.Fatal(err)
	}
	outer := preparedMultipart(t, "Parent")
	body := inner.Body()
	for range 2 {
		if err := outer.AppendPart(multipartPreparedPart(t, body)); err != nil {
			t.Fatal(err)
		}
	}
	cloned, err := outer.Clone()
	if err != nil || cloned == nil || cloned.PartCount() != 2 || duplicates != 1 {
		t.Fatalf("shared nested clone returned %v, %v with %d hook calls", cloned, err, duplicates)
	}
	a, b := cloned.PartAt(0), cloned.PartAt(1)
	left, leftErr := a.Body().Multipart()
	right, rightErr := b.Body().Multipart()
	if a == b || leftErr != nil || rightErr != nil || left == nil || left != right || left == inner {
		t.Fatal("clone did not detach the source while preserving the shared child and distinct immediate parts")
	}
	clear(payload)
	const innerWire = "--Shared\r\n\r\nA\x00B\r\n--Shared--\r\n"
	const outerPrefix = "--Parent\r\nContent-Type: multipart/mixed;boundary=Shared\r\n"
	partWire := fmt.Sprintf("%sContent-Length: %d\r\n\r\n%s\r\n", outerPrefix, len(innerWire), innerWire)
	requireMultipartWire(t, cloned, partWire+partWire+"--Parent--\r\n")
}

func TestMultipartWriteRejectsEmptyAndInconsistentLengths(t *testing.T) {
	for _, empty := range []*sip.Multipart{nil, preparedMultipart(t, "Empty")} {
		if n, err := empty.WriteToBuffer(make([]byte, 256)); n != 0 || err == nil {
			t.Fatalf("empty multipart emitted bytes: %d, %v", n, err)
		}
		if _, err := empty.RequiredCapacity(); err == nil {
			t.Fatal("empty multipart reported a usable capacity")
		}
	}
	for _, length := range []string{"0", "2", "4", "bad"} {
		m := preparedMultipart(t, "Lengths")
		p := multipartPreparedPart(t, multipartCountedBody(t, "text", "plain", "abc"))
		if err := p.AppendHeader(multipartGenericField(t, "Content-Type", "text/plain")); err != nil {
			t.Fatal(err)
		}
		if err := p.AppendHeader(multipartGenericField(t, "Content-Length", length)); err != nil {
			t.Fatal(err)
		}
		if err := m.AppendPart(p); err != nil {
			t.Fatal(err)
		}
		if n, err := m.WriteToBuffer(make([]byte, 256)); n != 0 || err == nil {
			t.Fatalf("bad explicit part length %q emitted bytes: %d, %v", length, n, err)
		}
	}
}

func TestMultipartNestedExplicitLengthDistinguishesMismatchFromCapacity(t *testing.T) {
	const innerWire = "--Inner\r\n\r\nabc\r\n--Inner--\r\n"
	const innerType = "multipart/mixed;boundary=Inner"
	takeParent := func(inner *sip.Multipart, length int) *sip.Multipart {
		t.Helper()
		parent := preparedMultipart(t, "Outer")
		part := multipartPreparedPart(t, inner.Body())
		for _, field := range []sip.Header{
			multipartGenericField(t, "Content-Type", innerType),
			multipartGenericField(t, "Content-Length", fmt.Sprint(length)),
		} {
			if err := part.AppendHeader(field); err != nil {
				t.Fatal(err)
			}
		}
		if err := parent.AppendPart(part); err != nil {
			t.Fatal(err)
		}
		return parent
	}
	takeSIP := func(body *sip.Multipart, length int) *sip.Message {
		t.Helper()
		message := publicResponseWithBody(t, body.Body())
		if length >= 0 {
			if err := message.AppendHeader(multipartGenericField(t, "Content-Length", fmt.Sprint(length))); err != nil {
				t.Fatal(err)
			}
		}
		return message
	}
	type boundedWire interface {
		RequiredCapacity() (int, error)
		WriteToBuffer(dst []byte) (int, error)
	}
	validateMismatch := func(t *testing.T, item boundedWire) {
		t.Helper()
		n, err := item.RequiredCapacity()
		if n != 0 || err == nil || errors.Is(err, io.ErrShortBuffer) || !strings.Contains(err.Error(), "Content-Length") {
			t.Errorf("RequiredCapacity = %d, %v; want a metadata mismatch", n, err)
		}
		n, err = item.WriteToBuffer(make([]byte, 4096))
		if n != 0 || err == nil || errors.Is(err, io.ErrShortBuffer) || !strings.Contains(err.Error(), "Content-Length") {
			t.Errorf("WriteToBuffer with ample capacity = %d, %v; want a metadata mismatch", n, err)
		}
	}
	inner := preparedMultipart(t, "Inner")
	if err := inner.AppendPart(multipartPreparedPart(t, multipartCountedBody(t, "", "", "abc"))); err != nil {
		t.Fatal(err)
	}
	declaredShort := len(innerWire) - 1
	invalidParent := takeParent(inner, declaredShort)
	t.Run("nested MIME length", func(t *testing.T) {
		validateMismatch(t, invalidParent)
	})
	t.Run("SIP with inconsistent nested MIME length", func(t *testing.T) {
		validateMismatch(t, takeSIP(invalidParent, -1))
	})
	t.Run("explicit SIP length", func(t *testing.T) {
		validateMismatch(t, takeSIP(inner, declaredShort))
	})

	correctParentWire := fmt.Sprintf("--Outer\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s\r\n--Outer--\r\n",
		innerType, len(innerWire), innerWire)
	requireMultipartWire(t, takeParent(inner, len(innerWire)), correctParentWire)
	requireMessageWire(t, takeSIP(inner, len(innerWire)), fmt.Sprintf(
		"SIP/2.0 200 Good\r\nContent-Length: %d\r\nContent-Type: %s\r\n\r\n%s", len(innerWire), innerType, innerWire))

	var calls int
	callbackBody, err := sip.NewApplicationBody(sip.MediaType{}, sip.ApplicationBody{
		HasMaxBytes: true,
		MaxBytes:    64,
		Write: func(dst []byte) (int, error) {
			calls++
			if len(dst) < len("abc") {
				return 0, io.ErrShortBuffer
			}
			return copy(dst, "abc"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	callbackInner := preparedMultipart(t, "Inner")
	if err := callbackInner.AppendPart(multipartPreparedPart(t, callbackBody)); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		item boundedWire
		want string
	}{
		{"MIME callback shorter than bound", takeParent(callbackInner, len(innerWire)), correctParentWire},
		{"SIP callback shorter than bound", takeSIP(callbackInner, len(innerWire)), fmt.Sprintf(
			"SIP/2.0 200 Good\r\nContent-Length: %d\r\nContent-Type: %s\r\n\r\n%s", len(innerWire), innerType, innerWire)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := calls
			bound, err := tt.item.RequiredCapacity()
			if err != nil || bound < len(tt.want) || calls != before {
				t.Fatalf("capacity = %d, %v with %d hook calls; want sufficient bound and no hook call", bound, err, calls-before)
			}
			dst := make([]byte, bound)
			n, err := tt.item.WriteToBuffer(dst)
			if err != nil || n != len(tt.want) || string(dst[:n]) != tt.want || calls != before+1 {
				t.Fatalf("write = %d, %v with %d calls, bytes %q; want %q", n, err, calls-before, dst, tt.want)
			}
		})
	}
}

func TestMultipartDirectApplicationPartDeclaredLengthMismatch(t *testing.T) {
	const payload = "abc"
	const unboundedWire = "--App\r\n\r\nabc\r\n--App--\r\n"
	var sizes []int
	write := func(dst []byte) (int, error) {
		sizes = append(sizes, len(dst))
		if len(dst) < len(payload) {
			return 0, io.ErrShortBuffer
		}
		return copy(dst, payload), nil
	}
	makeMIME := func(explicit bool, writer func([]byte) (int, error)) *sip.Multipart {
		t.Helper()
		body, err := sip.NewApplicationBody(sip.MediaType{}, sip.ApplicationBody{
			HasMaxBytes: true, MaxBytes: len(payload), Write: writer,
		})
		if err != nil {
			t.Fatal(err)
		}
		m := preparedMultipart(t, "App")
		part := multipartPreparedPart(t, body)
		if explicit {
			if err := part.AppendHeader(multipartGenericField(t, "Content-Length", "2")); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.AppendPart(part); err != nil {
			t.Fatal(err)
		}
		return m
	}
	t.Run("declared part length in ample destination", func(t *testing.T) {
		mime := makeMIME(true, write)
		for _, tt := range []struct {
			name  string
			write func([]byte) (int, error)
		}{
			{"standalone", mime.WriteToBuffer},
			{"enclosing SIP", publicResponseWithBody(t, mime.Body()).WriteToBuffer},
		} {
			t.Run(tt.name, func(t *testing.T) {
				sizes = nil
				n, err := tt.write(make([]byte, 4096))
				if n != 0 || err == nil || errors.Is(err, io.ErrShortBuffer) || !strings.Contains(err.Error(), "Content-Length") {
					t.Fatalf("write = %d, %v; want a declared length mismatch", n, err)
				}
				if len(sizes) != 1 || sizes[0] != 2 {
					t.Fatalf("application writer spans = %v; want one declared two-octet span", sizes)
				}
			})
		}
	})
	t.Run("genuinely short destination", func(t *testing.T) {
		mime := makeMIME(false, write)
		sizes = nil
		n, err := mime.WriteToBuffer(make([]byte, len(unboundedWire)-1))
		if n != 0 || !errors.Is(err, io.ErrShortBuffer) || len(sizes) != 1 || sizes[0] != 2 {
			t.Fatalf("write = %d, %v with callback spans %v; want short buffer", n, err, sizes)
		}
		requireMultipartWire(t, mime, unboundedWire)
	})
	t.Run("unrelated writer error", func(t *testing.T) {
		cause := errors.New("application entity unavailable")
		mime := makeMIME(true, func([]byte) (int, error) { return 0, cause })
		for _, encode := range []func([]byte) (int, error){mime.WriteToBuffer, publicResponseWithBody(t, mime.Body()).WriteToBuffer} {
			if n, err := encode(make([]byte, 4096)); n != 0 || !errors.Is(err, cause) {
				t.Fatalf("custom application failure = %d, %v", n, err)
			}
		}
	})
}

func TestMultipartSIPDeclaredLengthWritesDespiteUnknownExactCapacity(t *testing.T) {
	const payload = "abc"
	const mimeWire = "--App\r\n\r\nabc\r\n--App--\r\n"
	var writes int
	body, err := sip.NewApplicationBody(sip.MediaType{}, sip.ApplicationBody{
		HasMaxBytes: true,
		MaxBytes:    math.MaxInt,
		Write: func(dst []byte) (int, error) {
			writes++
			if len(dst) < len(payload) {
				return 0, io.ErrShortBuffer
			}
			return copy(dst, payload), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mime := preparedMultipart(t, "App")
	if err := mime.AppendPart(multipartPreparedPart(t, body)); err != nil {
		t.Fatal(err)
	}
	message := publicResponseWithBody(t, mime.Body())
	if err := message.AppendHeader(multipartGenericField(t, "Content-Length", fmt.Sprint(len(mimeWire)))); err != nil {
		t.Fatal(err)
	}
	n, err := message.RequiredCapacity()
	var capacity *sip.CapacityError
	if n != 0 || !errors.As(err, &capacity) || capacity.Kind != sip.CapacityOverflow || writes != 0 {
		t.Fatalf("RequiredCapacity = %d, %v with %d hook calls; want overflow before invoking writer", n, err, writes)
	}
	want := fmt.Sprintf("SIP/2.0 200 Good\r\nContent-Length: %d\r\nContent-Type: multipart/mixed;boundary=App\r\n\r\n%s",
		len(mimeWire), mimeWire)
	const guard = 0xb7
	dst := bytes.Repeat([]byte{guard}, len(want)+2)
	n, err = message.WriteToBuffer(dst[1 : len(dst)-1 : len(dst)-1])
	if err != nil || n != len(want) || string(dst[1:len(dst)-1]) != want || writes != 1 ||
		dst[0] != guard || dst[len(dst)-1] != guard {
		t.Fatalf("WriteToBuffer = %d, %v with %d hook calls, buffer %q", n, err, writes, dst)
	}
}

func TestMultipartParseLimits(t *testing.T) {
	for _, tt := range []struct {
		name, input string
	}{
		{"too many immediate parts", strings.Repeat("--Bound\r\n\r\na\r\n", 129) + "--Bound--"},
		{"too many part header octets", "--Bound\r\nX-Long: " + strings.Repeat("x", 64<<10) + "\r\n\r\na\r\n--Bound--"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if m, err := sip.ParseMultipart([]byte(tt.input), multipartMedia("mixed", "Bound")); m != nil || err == nil {
				t.Fatalf("out-of-limit input produced %v, %v", m, err)
			}
		})
	}
}

func TestMultipartRejectsCyclicOrTooDeepAttachments(t *testing.T) {
	first := preparedMultipart(t, "First")
	second := preparedMultipart(t, "Second")
	if err := first.AppendPart(multipartPreparedPart(t, second.Body())); err != nil {
		t.Fatal(err)
	}
	if err := second.AppendPart(multipartPreparedPart(t, first.Body())); err == nil || second.PartCount() != 0 {
		t.Fatal("multipart attachment formed a cycle or left an incomplete part")
	}

	const maximumDepth = 32
	deepest := preparedMultipart(t, "Box00")
	if err := deepest.AppendPart(multipartPreparedPart(t, multipartCountedBody(t, "", "", "leaf"))); err != nil {
		t.Fatal(err)
	}
	for depth := 1; depth <= maximumDepth; depth++ {
		parent := preparedMultipart(t, fmt.Sprintf("Box%02d", depth))
		part := multipartPreparedPart(t, deepest.Body())
		err := parent.AppendPart(part)
		if depth == maximumDepth {
			if err == nil || parent.PartCount() != 0 {
				t.Fatal("attachment beyond the multipart depth limit succeeded")
			}
		} else if err != nil || parent.PartAt(0) != part {
			t.Fatalf("attachment at depth %d failed: %v", depth+1, err)
		}
		deepest = parent
	}
}

func FuzzMultipartCounted(f *testing.F) {
	f.Add([]byte("--Fuzz\r\n\r\nA\x00B\r\n--Fuzz--"))
	f.Add([]byte("pre\r\n--Fuzz \t\r\nContent-Type: text/plain\r\n\r\nHi\r\n--Fuzz--\r\nepi"))
	f.Add([]byte("--Fuzz\r\n\r\npartial"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4096 {
			t.Skip()
		}
		const guard = 0xb7
		src := bytes.Repeat([]byte{guard}, len(data)+2)
		copy(src[1:], data)
		end := len(src) - 1
		m, err := sip.ParseMultipart(src[1:end:end], multipartMedia("mixed", "Fuzz"))
		if src[0] != guard || src[end] != guard || !bytes.Equal(src[1:end], data) {
			t.Fatal("multipart parser changed caller bytes")
		}
		if err != nil {
			if m != nil {
				t.Fatal("multipart parser returned a partial representation")
			}
			return
		}
		raw := m.Raw()
		if m.PartCount() < 1 || len(raw) != len(data) || cap(raw) != len(raw) || &raw[0] != &src[1] {
			t.Fatal("successful multipart did not retain the counted raw span")
		}
		for i := range m.PartCount() {
			p := requireMultipartPart(t, m, i)
			if body := p.Body(); body == nil || len(body.Bytes()) > len(raw) {
				t.Fatal("successful multipart returned an invalid counted part payload")
			}
		}
		dst := bytes.Repeat([]byte{guard}, len(data)+2)
		n, err := m.WriteToBuffer(dst[1:end:end])
		if err != nil || n != len(raw) || !bytes.Equal(dst[1:end], raw) || dst[0] != guard || dst[end] != guard {
			t.Fatalf("received multipart raw write = %d, %v", n, err)
		}
	})
}
