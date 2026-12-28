package sip_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func expectEntityHeaderProfile(t *testing.T, h sip.Header, options sip.HeaderWriteOptions, want string) {
	t.Helper()
	const guard = 0xb7
	dst := bytes.Repeat([]byte{guard}, len(want)+2)
	n, err := h.WriteToBufferWithOptions(dst[1:len(dst)-1:len(dst)-1], options)
	if err != nil || n != len(want) || string(dst[1:len(dst)-1]) != want {
		t.Fatalf("profile write = %d, %v, row %q; want %q", n, err, dst, want)
	}
	if dst[0] != guard || dst[len(dst)-1] != guard {
		t.Fatal("profile write exceeded its counted destination")
	}
	if n, err := h.WriteToBufferWithOptions(dst[1:2:2], options); n != 0 || !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("profile short write = %d, %v", n, err)
	}
}

func expectEntityMessageProfile(t *testing.T, m *sip.Message, options sip.HeaderWriteOptions, want string) {
	t.Helper()
	size, err := m.RequiredCapacityWithOptions(options)
	if err != nil || size < len(want) {
		t.Fatalf("profile capacity = %d, %v; want at least %d", size, err, len(want))
	}
	const guard = 0xb7
	dst := bytes.Repeat([]byte{guard}, size+2)
	n, err := m.WriteToBufferWithOptions(dst[1:size+1:size+1], options)
	if err != nil || n != len(want) || string(dst[1:1+n]) != want {
		t.Fatalf("profile write = %d, %v, wire %q; want %q", n, err, dst, want)
	}
	if dst[0] != guard || dst[size+1] != guard {
		t.Fatal("profile changed the destination guards")
	}
}

func TestEntityHeaderNamesAndLocalOutputProfiles(t *testing.T) {
	for _, tt := range []struct {
		kind               sip.HeaderType
		canonical, compact string
		input, normalized  string
	}{
		{sip.HeaderFrom, "From", "f", "sip:a@example.net", "<sip:a@example.net>"},
		{sip.HeaderTo, "To", "t", "sip:b@example.net", "<sip:b@example.net>"},
		{sip.HeaderContact, "Contact", "m", "sip:c@example.net", "<sip:c@example.net>"},
		{sip.HeaderVia, "Via", "v", "SIP/2.0/UDP proxy.example.net", "SIP/2.0/UDP proxy.example.net"},
		{sip.HeaderCallID, "Call-ID", "i", "Ab@Example.net", "Ab@Example.net"},
		{sip.HeaderCSeq, "CSeq", "CSeq", "001 OPTIONS", "1 OPTIONS"},
		{sip.HeaderSupported, "Supported", "k", "timer, 100rel", "timer, 100rel"},
		{sip.HeaderContentType, "Content-Type", "c", "text / plain", "text/plain"},
		{sip.HeaderContentLength, "Content-Length", "l", "00042", "42"},
	} {
		t.Run(tt.canonical, func(t *testing.T) {
			for _, name := range []string{strings.ToUpper(tt.canonical), strings.ToUpper(tt.compact)} {
				h := routingHeader(t, name, tt.input)
				if h.Type() != tt.kind || string(h.Name()) != tt.canonical || string(h.WireName()) != name {
					t.Fatalf("%q dispatch = %v %q %q", name, h.Type(), h.Name(), h.WireName())
				}
				expectEntityHeaderProfile(t, h, sip.HeaderWriteOptions{CompactNames: true}, tt.compact+": "+tt.normalized)
				expectEntityHeaderProfile(t, h, sip.HeaderWriteOptions{}, tt.canonical+": "+tt.normalized)
				requireRoutingWire(t, h, tt.canonical+": "+tt.normalized)
				if string(h.WireName()) != name || string(h.Value()) != tt.input {
					t.Fatal("selecting a write profile changed input recognition or representation")
				}
			}
		})
	}
}

func TestEntityGenericRegisteredFieldsUseTypedWireRules(t *testing.T) {
	h, err := sip.NewGenericHeader([]byte("K"), []byte("timer,100rel"))
	if err != nil || h.Type() != sip.HeaderGeneric {
		t.Fatalf("generic factory = %v, %v", h.Type(), err)
	}
	expectEntityHeaderProfile(t, h, sip.HeaderWriteOptions{}, "Supported: timer, 100rel")
	expectEntityHeaderProfile(t, h, sip.HeaderWriteOptions{CompactNames: true}, "k: timer, 100rel")
	if h.Type() != sip.HeaderGeneric || string(h.Name()) != "K" || string(h.Value()) != "timer,100rel" {
		t.Fatal("wire normalization changed a generic registered header")
	}

	invalid, err := sip.NewGenericHeader([]byte("Max-Forwards"), []byte("many"))
	if err != nil {
		t.Fatal(err)
	}
	if n, err := invalid.WriteToBuffer(make([]byte, 128)); n != 0 || err == nil {
		t.Fatalf("invalid generic registered header encoded: %d, %v", n, err)
	}
	msg, err := sip.Parse([]byte(frameTestStart + "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := msg.AppendHeader(invalid); err != nil {
		t.Fatal(err)
	}
	options := sip.HeaderWriteOptions{CompactNames: true}
	if _, err := msg.RequiredCapacityWithOptions(options); err == nil {
		t.Error("profile sized an invalid generic registered header")
	}
	if n, err := msg.WriteToBufferWithOptions(make([]byte, 256), options); n != 0 || err == nil {
		t.Fatalf("profile encoded an invalid generic registered header: %d, %v", n, err)
	}
}

func TestEntityMessageProfilesPreserveLegacyExplicitMetadata(t *testing.T) {
	const input = frameTestStart + "K: timer\r\n" +
		"Max-Forwards: 0070\r\nc: Text / Plain ; Charset = UTF-8\r\nl: 003\r\n\r\nA\x00B"
	m, err := sip.Parse([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	requireMessageWire(t, m, frameTestStart+"Supported: timer\r\n"+
		"Max-Forwards: 70\r\nc: Text / Plain ; Charset = UTF-8\r\nl: 003\r\n\r\nA\x00B")
	expectEntityMessageProfile(t, m, sip.HeaderWriteOptions{}, frameTestStart+"Supported: timer\r\n"+
		"Max-Forwards: 70\r\nContent-Type: Text/Plain;Charset=UTF-8\r\nContent-Length: 3\r\n\r\nA\x00B")
	expectEntityMessageProfile(t, m, sip.HeaderWriteOptions{CompactNames: true}, frameTestStart+"k: timer\r\n"+
		"Max-Forwards: 70\r\nc: Text/Plain;Charset=UTF-8\r\nl: 3\r\n\r\nA\x00B")
	if index, header, found := m.FindHeaderByName([]byte("supported"), nil, 0); !found || index != 0 || string(header.WireName()) != "K" {
		t.Fatalf("profile selection altered lookup: %d %q %t", index, header.WireName(), found)
	}

	generated, err := sip.Parse([]byte(frameTestStart + "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	expectEntityMessageProfile(t, generated, sip.HeaderWriteOptions{}, frameTestStart+"Content-Length: 0\r\n\r\n")
	expectEntityMessageProfile(t, generated, sip.HeaderWriteOptions{CompactNames: true}, frameTestStart+"l: 0\r\n\r\n")
	body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte("A\x00B"))
	if err != nil {
		t.Fatal(err)
	}
	if err := generated.SetBody(body); err != nil {
		t.Fatal(err)
	}
	expectEntityMessageProfile(t, generated, sip.HeaderWriteOptions{}, frameTestStart+
		"Content-Type: text/plain\r\nContent-Length: 3\r\n\r\nA\x00B")
	expectEntityMessageProfile(t, generated, sip.HeaderWriteOptions{CompactNames: true}, frameTestStart+
		"c: text/plain\r\nl: 3\r\n\r\nA\x00B")
}

func expectEntityList(t *testing.T, h sip.Header, kind sip.HeaderType, want []string) {
	t.Helper()
	values, ok := h.ListValues()
	if !ok || h.Type() != kind || len(values) != len(want) {
		t.Fatalf("%q kind %v entries %q present %t; want %v %q", h.Name(), h.Type(), values, ok, kind, want)
	}
	for i, value := range values {
		if string(value) != want[i] || cap(value) != len(value) {
			t.Fatalf("%q entry %d = %q with cap %d; want %q counted exactly", h.Name(), i, value, cap(value), want[i])
		}
	}
}

func TestEntityCapabilityListsAndPresence(t *testing.T) {
	for _, tt := range []struct {
		name, input string
		kind        sip.HeaderType
		entries     []string
	}{
		{"Accept", "text/*;level=1;q=0.2, application/SDP, */*;q=0.1", sip.HeaderAccept, []string{"text/*;level=1;q=0.2", "application/SDP", "*/*;q=0.1"}},
		{"Accept", "application/example;note=\"one,two\", text/plain", sip.HeaderAccept, []string{"application/example;note=\"one,two\"", "text/plain"}},
		{"Allow", "INVITE, x-Ping, invite", sip.HeaderAllow, []string{"INVITE", "x-Ping", "invite"}},
		{"Require", "one,two,one", sip.HeaderRequire, []string{"one", "two", "one"}},
		{"Unsupported", "one,two,one", sip.HeaderUnsupported, []string{"one", "two", "one"}},
	} {
		h := routingHeader(t, tt.name, tt.input)
		expectEntityList(t, h, tt.kind, tt.entries)
		requireRoutingWire(t, h, tt.name+": "+strings.Join(tt.entries, ", "))
	}
	for _, tt := range []struct {
		name string
		kind sip.HeaderType
	}{
		{"Accept", sip.HeaderAccept}, {"Allow", sip.HeaderAllow}, {"Supported", sip.HeaderSupported},
	} {
		h := routingHeader(t, tt.name, "")
		expectEntityList(t, h, tt.kind, nil)
		requireRoutingWire(t, h, tt.name+": ")
	}
	for _, name := range []string{"Require", "Unsupported"} {
		if h, _, err := sip.ParseHeaderValue([]byte(name), nil); err == nil {
			if _, err := h.WriteToBuffer(make([]byte, 128)); err == nil {
				t.Errorf("empty required option tags encoded as %s", name)
			}
		}
	}
	rows, err := sip.ParseHeaderList(nil, []byte("Supported: timer, 100rel\r\nX-Example: marker\r\nk: path, timer"), sip.HeaderListOptions{})
	if err != nil || len(rows) != 3 || rows[1].Type() != sip.HeaderGeneric {
		t.Fatalf("repeated list parse = %v, %v", rows, err)
	}
	expectEntityList(t, rows[0], sip.HeaderSupported, []string{"timer", "100rel"})
	expectEntityList(t, rows[2], sip.HeaderSupported, []string{"path", "timer"})
	if _, found := (sip.Header{}).ListValues(); found {
		t.Fatal("absent header reported an explicit empty list")
	}
}

func TestEntityCapabilityListCapacity(t *testing.T) {
	tags := make([]string, 33)
	for i := range tags {
		tags[i] = fmt.Sprintf("tag%02d", i)
	}
	for _, count := range []int{32, 33} {
		h := routingHeader(t, "k", strings.Join(tags[:count], ","))
		expectEntityList(t, h, sip.HeaderSupported, tags[:32])
		requireRoutingWire(t, h, "Supported: "+strings.Join(tags[:32], ", "))
	}
	invalid := strings.Join(tags[:32], ",") + ",invalid tag"
	if _, _, err := sip.ParseHeaderValue([]byte("k"), []byte(invalid)); err == nil {
		t.Fatal("ignored malformed surplus entry after retained list capacity")
	}
}

func TestEntityNumericFieldsAndRetryAfter(t *testing.T) {
	for _, tt := range []struct {
		name, input, normalized string
		kind                    sip.HeaderType
		value                   uint64
	}{
		{"Max-Forwards", "0", "0", sip.HeaderMaxForwards, 0},
		{"Max-Forwards", "255", "255", sip.HeaderMaxForwards, 255},
		{"Max-Forwards", "0070", "70", sip.HeaderMaxForwards, 70},
		{"Expires", "000", "0", sip.HeaderExpires, 0},
		{"Expires", "4294967295", "4294967295", sip.HeaderExpires, 4294967295},
		{"Min-Expires", "000", "0", sip.HeaderMinExpires, 0},
		{"Min-Expires", "4294967295", "4294967295", sip.HeaderMinExpires, 4294967295},
		{"Content-Length", "00042", "42", sip.HeaderContentLength, 42},
		{"L", "0", "0", sip.HeaderContentLength, 0},
	} {
		h := routingHeader(t, tt.name, tt.input)
		got, ok := h.NumericValue()
		if !ok || h.Type() != tt.kind || got != tt.value {
			t.Fatalf("%s: %s numeric projection = %d, present %t, kind %v", tt.name, tt.input, got, ok, h.Type())
		}
		canonical := tt.name
		if tt.kind == sip.HeaderContentLength {
			canonical = "Content-Length"
		}
		requireRoutingWire(t, h, canonical+": "+tt.normalized)
	}
	for name, values := range map[string][]string{
		"Max-Forwards":   {"-1", "+1", "1.5", "70, 71", "", "256"},
		"Expires":        {"-1", "60s", "4294967296"},
		"Min-Expires":    {"-1", "60s", "4294967296"},
		"Retry-After":    {"-1", "1.5", "", "4294967296"},
		"Content-Length": {"+1", "-1", "1.5", "abc", ""},
	} {
		for _, value := range values {
			if _, _, err := sip.ParseHeaderValue([]byte(name), []byte(value)); err == nil {
				t.Errorf("accepted invalid %s: %q", name, value)
			}
		}
	}
	const value = "00120 (later today);duration=30;flag;note=\"blue green\""
	h := routingHeader(t, "Retry-After", value)
	retry, ok := h.RetryAfter()
	if !ok || h.Type() != sip.HeaderRetryAfter || retry.Delay != 120 || string(retry.Comment) != "later today" || len(retry.Parameters) != 3 {
		t.Fatalf("Retry-After projection = %+v, %t", retry, ok)
	}
	for i, want := range []struct {
		name, text string
		hasValue   bool
	}{{"duration", "30", true}, {"flag", "", false}, {"note", "\"blue green\"", true}} {
		got := retry.Parameters[i]
		if string(got.Name) != want.name || string(got.Value) != want.text || got.HasValue != want.hasValue {
			t.Fatalf("Retry-After parameter %d = %+v; want %+v", i, got, want)
		}
	}
	clear(retry.Comment)
	clear(retry.Parameters[0].Value)
	requireRoutingWire(t, h, "Retry-After: 120 (later today);duration=30;flag;note=\"blue green\"")
	for _, input := range []string{"0", "0 ()"} {
		row := routingHeader(t, "Retry-After", input)
		got, ok := row.RetryAfter()
		if !ok || got.Delay != 0 || (got.Comment != nil) != strings.HasSuffix(input, "()") {
			t.Fatalf("zero Retry-After comment presence for %q = %+v", input, got)
		}
		requireRoutingWire(t, row, "Retry-After: "+input)
	}
}

func expectEntityMedia(t *testing.T, h sip.Header, major, subtype string, params ...[2]string) sip.MediaType {
	t.Helper()
	m, ok := h.ContentType()
	if !ok || h.Type() != sip.HeaderContentType || string(m.Type) != major || string(m.Subtype) != subtype ||
		len(m.Parameters) != len(params) {
		t.Fatalf("Content-Type projection = %+v, present %t; want %s/%s %v", m, ok, major, subtype, params)
	}
	for i, want := range params {
		if got := m.Parameters[i]; string(got.Name) != want[0] || string(got.Value) != want[1] {
			t.Fatalf("media parameter %d = %q:%q; want %q", i, got.Name, got.Value, want)
		}
	}
	return m
}

func TestEntityMediaTypeWireAndDuplicates(t *testing.T) {
	h := routingHeader(t, "c", "Text / Plain ; Charset = UTF-8 ; note=\"Blue, Green\"")
	expectEntityMedia(t, h, "Text", "Plain", [2]string{"Charset", "UTF-8"}, [2]string{"note", "Blue, Green"})
	requireRoutingWire(t, h, "Content-Type: Text/Plain;Charset=UTF-8;note=\"Blue, Green\"")
	for _, value := range []string{"/plain", "text/", "text/plain, application/sdp"} {
		if _, _, err := sip.ParseHeaderValue([]byte("c"), []byte(value)); err == nil {
			t.Errorf("accepted invalid media description %q", value)
		}
	}
	const duplicate = "text/plain;part=One;PART=Two"
	dup := routingHeader(t, "Content-Type", duplicate)
	expectEntityMedia(t, dup, "text", "plain", [2]string{"part", "One"}, [2]string{"PART", "Two"})
	if n, err := dup.WriteToBuffer(make([]byte, 128)); n != 0 || err == nil {
		t.Fatalf("accepted duplicate parameters on standalone wire: %d, %v", n, err)
	}
	for _, rows := range []string{
		"Content-Type: " + duplicate + "\r\n",
		"Content-Type: text/plain\r\nc: application/example\r\n",
		"Max-Forwards: 1\r\nmax-forwards: 2\r\n",
		"Expires: 1\r\nExpires: 2\r\n",
		"Min-Expires: 1\r\nMin-Expires: 2\r\n",
		"Retry-After: 1\r\nRetry-After: 2\r\n",
		"l: 0\r\nContent-Length: 0\r\n",
	} {
		var diagnostics int
		parser := sip.NewParser(sip.ParserOptions{Diagnostic: func(*sip.ParseError) { diagnostics++ }})
		msg, err := parser.Parse([]byte(frameTestStart+rows+"\r\n"), nil)
		if err != nil || msg.HeaderCount() != strings.Count(rows, "\r\n") || diagnostics != 0 {
			t.Fatalf("structural duplicate rejected: %q, error %v and %d diagnostics", rows, err, diagnostics)
		}
		for _, options := range []sip.HeaderWriteOptions{{}, {CompactNames: true}} {
			if _, err := msg.RequiredCapacityWithOptions(options); err == nil {
				t.Errorf("capacity accepted duplicate in %q", rows)
			}
			if n, err := msg.WriteToBufferWithOptions(make([]byte, 4096), options); n != 0 || err == nil {
				t.Errorf("write accepted duplicate in %q: %d, %v", rows, n, err)
			}
		}
	}
}

func TestEntityMediaEscapedDELQuotedPair(t *testing.T) {
	const wireValue = "text/plain;note=\"a\\\x7fb\""
	h := routingHeader(t, "Content-Type", wireValue)
	expectEntityMedia(t, h, "text", "plain", [2]string{"note", "a\x7fb"})
	requireRoutingWire(t, h, "Content-Type: "+wireValue)
	if _, _, err := sip.ParseHeaderValue([]byte("Content-Type"), []byte("text/plain;note=\"a\x7fb\"")); err == nil {
		t.Fatal("accepted unescaped DEL as quoted text")
	}
	m, err := sip.Parse([]byte(frameTestStart + "c: " + wireValue + "\r\nl: 1\r\n\r\nA"))
	if err != nil || m.Body() == nil || m.HeaderCount() != 2 {
		t.Fatalf("typed entity with quoted-pair DEL could not be parsed: %v", err)
	}
	entity := m.Body().MediaType()
	if len(entity.Parameters) != 1 || string(entity.Parameters[0].Value) != "a\x7fb" {
		t.Fatalf("body media description not decoded: %+v", entity)
	}
	requireMessageWire(t, m, frameTestStart+"c: "+wireValue+"\r\nl: 1\r\n\r\nA")
	expectEntityMessageProfile(t, m, sip.HeaderWriteOptions{}, frameTestStart+
		"Content-Type: "+wireValue+"\r\nContent-Length: 1\r\n\r\nA")
	cloned, err := m.Body().Clone()
	if err != nil {
		t.Fatal(err)
	}
	generatedBody, err := sip.NewBody(cloned.MediaType(), cloned.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	generated, err := sip.Parse([]byte(frameTestStart + "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := generated.SetBody(generatedBody); err != nil {
		t.Fatal(err)
	}
	expectEntityMessageProfile(t, generated, sip.HeaderWriteOptions{CompactNames: true}, frameTestStart+
		"c: "+wireValue+"\r\nl: 1\r\n\r\nA")
}

func TestEntityMediaTypeMatchModes(t *testing.T) {
	h := routingHeader(t, "c", "Text/Plain;Charset=UTF-8;note=Hello")
	left, _ := h.ContentType()
	for _, tt := range []struct {
		input string
		wants [3]bool
	}{
		{"text/plain;charset=US-ASCII", [3]bool{true, false, false}},
		{"TEXT/PLAIN;charset=UTF-8", [3]bool{true, true, false}},
		{"text/plain;NOTE=Hello;charset=UTF-8", [3]bool{true, true, true}},
		{"text/plain;NOTE=Hello;charset=utf-8", [3]bool{true, false, false}},
		{"text/plain;note=\"Hello\";charset=UTF-8", [3]bool{true, true, true}},
		{"text/html;NOTE=Hello;charset=UTF-8", [3]bool{}},
	} {
		row := routingHeader(t, "Content-Type", tt.input)
		right, _ := row.ContentType()
		for i, mode := range []sip.MediaMatchMode{sip.MediaTypeOnly, sip.MediaSharedParameters, sip.MediaAllParameters} {
			if got, reverse := left.Match(right, mode), right.Match(left, mode); got != tt.wants[i] || reverse != got {
				t.Errorf("media comparison %q mode %v = %t reverse %t; want %t", tt.input, mode, got, reverse, tt.wants[i])
			}
		}
	}
}

func TestEntityEnvelopeRecoveryDiagnosticOrder(t *testing.T) {
	const input = frameTestStart + "X-Before: present\r\nMax-Forwards: many\r\n" +
		"Missing-Colon value\r\nX-After: present\r\n\r\n"
	var diagnostics []*sip.ParseError
	configured := sip.NewParser(sip.ParserOptions{Diagnostic: func(got *sip.ParseError) {
		diagnostics = append(diagnostics, got)
	}})
	for _, parse := range []func([]byte) (*sip.Message, error){
		sip.Parse,
		func(src []byte) (*sip.Message, error) { return configured.Parse(src, nil) },
	} {
		m, err := parse([]byte(input))
		if err != nil || m.HeaderCount() != 2 {
			t.Fatalf("recovered envelope = %v, %v", m, err)
		}
		for i, name := range []string{"X-Before", "X-After"} {
			h, _ := m.HeaderAt(i)
			if h.Type() != sip.HeaderGeneric || string(h.Name()) != name || string(h.Value()) != "present" {
				t.Fatalf("recovered row %d = %q: %q", i, h.Name(), h.Value())
			}
		}
	}
	if len(diagnostics) != 2 {
		t.Fatalf("diagnostic count = %d", len(diagnostics))
	}
	for i, name := range []string{"Max-Forwards", "Missing-Colon"} {
		got := diagnostics[i]
		if got.Kind != sip.ParseSyntax || got.Section != sip.ParseHeader || got.Line != 3+i || got.Header != name || got.Cause == nil {
			t.Errorf("diagnostic %d = %+v", i, got)
		}
	}
}

func TestEntityStandaloneListRecoveryAndAmpersandScope(t *testing.T) {
	initial, err := sip.NewGenericHeader([]byte("X-Initial"), []byte("seed"))
	if err != nil {
		t.Fatal(err)
	}
	for _, stop := range []bool{false, true} {
		const input = "X-Before: first\r\nMax-Forwards: many\r\nMissing-Colon value\r\nX-After: final"
		var diagnostics []*sip.ParseError
		options := sip.HeaderListOptions{StopOnError: stop, Diagnostic: func(got *sip.ParseError) {
			diagnostics = append(diagnostics, got)
		}}
		src := []byte("!" + input + "?")
		end := len(src) - 1
		rows, err := sip.ParseHeaderList([]sip.Header{initial}, src[1:end:end], options)
		want := []string{"X-Initial", "X-Before"}
		if stop {
			var typed *sip.ParseError
			if !errors.As(err, &typed) || typed.Header != "Max-Forwards" || len(diagnostics) != 1 {
				t.Fatalf("stop parse = %v; diagnostics %v", err, diagnostics)
			}
		} else {
			want = append(want, "X-After")
			if err != nil || len(diagnostics) != 2 || diagnostics[1].Header != "Missing-Colon" || diagnostics[1].Line != 3 {
				t.Fatalf("recover parse = %v; diagnostics %v", err, diagnostics)
			}
		}
		if len(rows) != len(want) || string(src) != "!"+input+"?" {
			t.Fatalf("prefix length %d; want %d with unchanged input", len(rows), len(want))
		}
		for i, name := range want {
			if string(rows[i].Name()) != name {
				t.Fatalf("output row %d = %q, want %q", i, rows[i].Name(), name)
			}
		}
		if diagnostics[0].Line != 2 || diagnostics[0].Kind != sip.ParseSyntax || diagnostics[0].Section != sip.ParseHeader {
			t.Fatalf("first field diagnostic = %+v", diagnostics[0])
		}
	}

	const input = "Max-Forwards: 70&Content-Length: 0\r\nX-Generic: a&Content-Length: 5&b"
	rows, err := sip.ParseHeaderList(nil, []byte(input), sip.HeaderListOptions{})
	if err != nil || len(rows) != 3 ||
		rows[0].Type() != sip.HeaderMaxForwards || rows[1].Type() != sip.HeaderContentLength ||
		rows[2].Type() != sip.HeaderGeneric || string(rows[2].Value()) != "a&Content-Length: 5&b" {
		t.Fatalf("ampersand handling = %v, %v", rows, err)
	}
	for i, want := range []uint64{70, 0} {
		got, ok := rows[i].NumericValue()
		if !ok || got != want {
			t.Errorf("numeric row %d value = %d, present %t", i, got, ok)
		}
	}
}

func TestEntityStandaloneLongNumericAmpersandLine(t *testing.T) {
	const entryCount = 2048
	const invalidIndex = entryCount / 2
	var line strings.Builder
	for i := range entryCount {
		if i > 0 {
			line.WriteString("& \t")
		}
		if i == invalidIndex {
			line.WriteString("Expires: invalid")
		} else if i%2 == 0 {
			fmt.Fprintf(&line, "Expires: %d", i)
		} else {
			fmt.Fprintf(&line, "Min-Expires: %d", i)
		}
	}
	var diagnostics []*sip.ParseError
	rows, err := sip.ParseHeaderList(nil, []byte(line.String()), sip.HeaderListOptions{
		Diagnostic: func(got *sip.ParseError) { diagnostics = append(diagnostics, got) },
	})
	if err != nil || len(rows) != entryCount-1 || len(diagnostics) != 1 || diagnostics[0].Header != "Expires" || diagnostics[0].Line != 1 {
		t.Fatalf("long numeric line gave %d rows, error %v and diagnostics %v", len(rows), err, diagnostics)
	}
	for i, h := range rows {
		want := i
		if i >= invalidIndex {
			want++
		}
		kind := sip.HeaderExpires
		if want%2 != 0 {
			kind = sip.HeaderMinExpires
		}
		if number, ok := h.NumericValue(); !ok || h.Type() != kind || number != uint64(want) {
			t.Fatalf("numeric row %d = %v, %d, present %t; want %v, %d", i, h.Type(), number, ok, kind, want)
		}
	}
}

func TestEntityContentLengthRawWhitespaceAndFolds(t *testing.T) {
	for _, tt := range []struct {
		name, input string
		valid       bool
	}{
		{"one predigit fold", "\r\n\t2", true},
		{"horizontal whitespace before predigit fold", " \r\n\t2", false},
		{"trailing fold", " 2\r\n \t", false},
		{"trailing horizontal whitespace", " 2 \t", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, consumed, err := sip.ParseHeaderValue([]byte("l"), []byte(tt.input))
			if (err == nil) != tt.valid {
				t.Fatalf("standalone Content-Length parse = %q, %d, %v", h.Value(), consumed, err)
			}
			var diagnostics []*sip.ParseError
			p := sip.NewParser(sip.ParserOptions{Diagnostic: func(got *sip.ParseError) {
				diagnostics = append(diagnostics, got)
			}})
			msg, err := p.Parse([]byte(frameTestStart+"l:"+tt.input+"\r\n\r\nok"), nil)
			if err != nil {
				t.Fatalf("Content-Length should not prevent structural message parsing: %v", err)
			}
			if !tt.valid {
				if msg.HeaderCount() != 0 || len(diagnostics) != 1 || diagnostics[0].Line != 2 || diagnostics[0].Section != sip.ParseHeader {
					t.Fatalf("invalid Content-Length produced %d rows and diagnostics %v", msg.HeaderCount(), diagnostics)
				}
				return
			}
			if number, ok := h.NumericValue(); !ok || number != 2 || consumed != len(tt.input) {
				t.Fatalf("valid folded Content-Length = %d, %t with count %d", number, ok, consumed)
			}
			framed, found := msg.HeaderAt(0)
			if number, ok := framed.NumericValue(); !found || !ok || number != 2 || len(diagnostics) != 0 {
				t.Fatalf("envelope Content-Length = %d, %t; diagnostics %v", number, ok, diagnostics)
			}
		})
	}
}

func TestEntityQuotedPairBeforeFold(t *testing.T) {
	const value = "text/plain;note=\"a\\\t\r\n\tb\""
	want := [2]string{"note", "a\t b"}
	t.Run("standalone", func(t *testing.T) {
		h := routingHeader(t, "Content-Type", value)
		expectEntityMedia(t, h, "text", "plain", want)
	})
	t.Run("dangling backslash", func(t *testing.T) {
		const dangling = "text/plain;note=\"a\\\r\n\tb\""
		if _, _, err := sip.ParseHeaderValue([]byte("Content-Type"), []byte(dangling)); err == nil {
			t.Fatal("accepted a backslash followed immediately by CRLF in quoted text")
		}
	})
	t.Run("body metadata", func(t *testing.T) {
		m, err := sip.Parse([]byte(frameTestStart + "c: " + value + "\r\nl: 1\r\n\r\nA"))
		if err != nil || m.Body() == nil || m.HeaderCount() != 2 {
			t.Fatalf("folded media quoted pair could not be parsed in an envelope: %v", err)
		}
		media := m.Body().MediaType()
		if len(media.Parameters) != 1 || string(media.Parameters[0].Name) != want[0] || string(media.Parameters[0].Value) != want[1] {
			t.Fatalf("folded body media parameter = %+v, want %q", media.Parameters, want)
		}
	})
}

func TestEntityTypedCopiesOutliveScratchAndSnapshots(t *testing.T) {
	const rows = "k: timer, path\r\nContent-Type: application/example;note=\"blue green\"\r\n"
	input := []byte(frameTestStart + rows + "\r\n")
	var parser sip.Parser
	var scratch sip.Scratch
	m, err := parser.Parse(input, &scratch)
	if err != nil || m.HeaderCount() != 2 {
		t.Fatalf("typed copy source = %v, %v", m, err)
	}
	h, _ := m.HeaderAt(0)
	shallow := h
	values, _ := shallow.ListValues()
	if len(values) != 2 || string(values[0]) != "timer" {
		t.Fatal("shallow typed header lost its list while source lived")
	}
	values[0] = nil
	expectEntityList(t, h, sip.HeaderSupported, []string{"timer", "path"})
	listClone := h.Clone()
	media, _ := m.HeaderAt(1)
	mediaClone := media.Clone()
	messageClone, err := m.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.Parse([]byte(frameTestStart+"Supported: updated\r\nc: text/plain\r\n\r\n"), &scratch); err != nil {
		t.Fatal(err)
	}
	clear(input)
	expectEntityList(t, listClone, sip.HeaderSupported, []string{"timer", "path"})
	mediaSnapshot := expectEntityMedia(t, mediaClone, "application", "example", [2]string{"note", "blue green"})
	clear(mediaSnapshot.Type)
	clear(mediaSnapshot.Parameters[0].Value)
	requireRoutingWire(t, mediaClone, "Content-Type: application/example;note=\"blue green\"")
	expectEntityMessageProfile(t, messageClone, sip.HeaderWriteOptions{}, frameTestStart+
		"Supported: timer, path\r\nContent-Type: application/example;note=\"blue green\"\r\nContent-Length: 0\r\n\r\n")
}

func TestEntityURIHeaderRegistryAliasMatching(t *testing.T) {
	for _, tt := range []struct {
		left, right string
		matches     bool
	}{
		{"K=timer", "Supported=timer", true},
		{"C=text/plain", "Content-Type=text/plain", true},
		{"L=0", "Content-Length=0", true},
		{"f=alice", "From=alice", true},
		{"i=AbC", "Call-ID=abc", false},
		{"k=timer", "Supported=path", false},
		{"X-Unregistered=Exact", "x-unregistered=Exact", true},
		{"X-Unregistered=Exact", "x-unregistered=exact", false},
		{"Priority=Urgent", "priority=urgent", true},
	} {
		left := publicURI(t, []byte("sip:a@example.net?"+tt.left))
		right := publicURI(t, []byte("sip:a@example.net?"+tt.right))
		for _, protocol := range []bool{false, true} {
			options := sip.SIPURIMatchOptions{Protocol: protocol}
			if got, reverse := left.Match(right, options), right.Match(left, options); got != tt.matches || reverse != got {
				t.Errorf("URI headers %q/%q protocol %t = %t reverse %t; want %t", tt.left, tt.right, protocol, got, reverse, tt.matches)
			}
		}
	}
	left := publicURI(t, []byte("sip:a@example.net?k=Timer"))
	right := publicURI(t, []byte("sip:a@example.net?Supported=timer"))
	for _, protocol := range []bool{false, true} {
		options := sip.SIPURIMatchOptions{Protocol: protocol, HeaderEqual: func(name, left, right []byte) bool {
			return bytes.EqualFold(name, []byte("Supported")) && bytes.EqualFold(left, right)
		}}
		if !left.Match(right, options) || !right.Match(left, options) {
			t.Errorf("field-specific comparator received an unresolved alias in protocol mode %t", protocol)
		}
	}
}

func TestEntityURIHeaderDefaultAliasMatchingAllocations(t *testing.T) {
	for _, tt := range []struct {
		name, left, right string
	}{
		{"one alias", "k=timer", "Supported=timer"},
		{"repeated aliases", "k=path&K=timer&k=timer&k=100rel", "Supported=100rel&supported=timer&Supported=timer&Supported=path"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			left := publicURI(t, []byte("sip:a@example.net?"+tt.left))
			right := publicURI(t, []byte("sip:a@example.net?"+tt.right))
			for _, protocol := range []bool{false, true} {
				options := sip.SIPURIMatchOptions{Protocol: protocol}
				allocations := testing.AllocsPerRun(100, func() {
					if !left.Match(right, options) || !right.Match(left, options) {
						t.Fatalf("default alias match failed in protocol mode %t", protocol)
					}
				})
				if allocations != 0 {
					t.Errorf("default alias match in protocol mode %t allocated %.2f times per two calls", protocol, allocations)
				}
			}
		})
	}
}

func FuzzEntityHeaderValue(f *testing.F) {
	f.Add(uint8(0), []byte("application/example;note=\"one,two\", text/plain"))
	f.Add(uint8(3), []byte("path,100rel"))
	f.Add(uint8(5), []byte("0070"))
	f.Add(uint8(8), []byte("00120 (later today);duration=30;note=\"blue green\""))
	f.Add(uint8(9), []byte("00042\r\nX-Next: untouched"))
	f.Add(uint8(10), []byte("Text / Plain ; Charset = UTF-8 ; note=\"Blue, Green\""))
	f.Fuzz(func(t *testing.T, index uint8, value []byte) {
		const maximum = 2048
		if len(value) > maximum {
			t.Skip()
		}
		names := [...]string{"Accept", "Allow", "Require", "k", "Unsupported", "Max-Forwards",
			"Expires", "Min-Expires", "Retry-After", "l", "c"}
		name := []byte(names[int(index)%len(names)])
		const guard = 0xb7
		src := bytes.Repeat([]byte{guard}, len(value)+2)
		copy(src[1:], value)
		end := len(src) - 1
		h, consumed, err := sip.ParseHeaderValue(name, src[1:end:end])
		if src[0] != guard || src[end] != guard || !bytes.Equal(src[1:end], value) {
			t.Fatal("typed parse modified input or guards")
		}
		if err != nil {
			return
		}
		if consumed < 0 || consumed > len(value) || cap(h.Value()) != len(h.Value()) {
			t.Fatalf("bad typed parse extent %d for %d bytes", consumed, len(value))
		}
		const output = 4 * maximum
		dst := bytes.Repeat([]byte{guard}, output+2)
		n, err := h.WriteToBufferWithOptions(dst[1:output+1:output+1], sip.HeaderWriteOptions{CompactNames: index%2 != 0})
		if dst[0] != guard || dst[output+1] != guard || !bytes.Equal(src[1:end], value) {
			t.Fatal("typed serialization modified source or output guards")
		}
		if err != nil {
			if n != 0 || errors.Is(err, io.ErrShortBuffer) {
				t.Fatalf("typed write = %d, %v in %d bytes of output space", n, err, output)
			}
			return
		}
		rowName, rowValue, found := bytes.Cut(dst[1:n+1], []byte(": "))
		if !found || len(rowName) == 0 || bytes.ContainsAny(rowValue, "\r\n") {
			t.Fatalf("invalid single entity output %q", dst[1:n+1])
		}
		got, size, err := sip.ParseHeaderValue(rowName, rowValue)
		if err != nil || size != len(rowValue) || got.Type() != h.Type() {
			t.Fatalf("typed round trip of %q returned %d and %v", dst[1:n+1], size, err)
		}
	})
}
