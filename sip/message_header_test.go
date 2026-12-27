package sip

import (
	"bytes"
	"testing"
)

func TestPrivateMessageHeaderOrderedRows(t *testing.T) {
	const rows = "X-Mode \t: \tNord, été \t\r\n" +
		"X-Empty:\r\n" +
		"x-mode: Sud\r\n"
	const remainder = "\r\nbody\x00"
	src := []byte(rows + remainder)
	scratch := make([]byte, 0, 64)
	offset := 0
	for _, want := range []struct {
		wire, name, value string
	}{
		{"X-Mode \t: \tNord, été \t\r\n", "X-Mode", "Nord, été \t"},
		{"X-Empty:\r\n", "X-Empty", ""},
		{"x-mode: Sud\r\n", "x-mode", "Sud"},
	} {
		h, n, lines, err := scanMessageHeader(src[offset:], &scratch)
		if err != nil || n != len(want.wire) || lines != 1 {
			t.Fatalf("scan at %d = %d bytes, %d lines, %v, want %d bytes and one line", offset, n, lines, err, len(want.wire))
		}
		requirePrivateMessageHeader(t, h, want.name, want.value, messageHeaderGeneric)
		if &h.name[0] != &src[offset] {
			t.Fatal("ordinary row name does not borrow its source")
		}
		if len(h.value) != 0 {
			valueOffset := bytes.Index(src[offset:offset+n], []byte(want.value))
			if valueOffset < 0 || &h.value[0] != &src[offset+valueOffset] {
				t.Fatal("ordinary row value does not borrow its source")
			}
		}
		offset += n
	}
	if len(scratch) != 0 || offset != len(rows) || string(src) != rows+remainder {
		t.Fatalf("ordinary scan result: scratch %q, consumed %d, input %q", scratch, offset, src)
	}
}

func TestPrivateMessageHeaderUnfolding(t *testing.T) {
	for _, tc := range []struct {
		label, wire, value string
		lines              int
	}{
		{
			"multiple continuations",
			"X-Trace: first\r\n\tsecond\r\n \tthird \t\r\n",
			"first second third \t",
			3,
		},
		{
			"folded separator",
			"X-Trace:\r\n \tfirst\r\n",
			"first",
			2,
		},
		{
			"interior whitespace outside a fold",
			"X-Trace: first\t  sample\r\n\tsecond\r\n",
			"first\t  sample second",
			2,
		},
		{
			"whitespace adjoining a fold",
			"X-Trace: first \t\r\n \tsecond\r\n",
			"first second",
			2,
		},
	} {
		t.Run(tc.label, func(t *testing.T) {
			const next = "X-Next: untouched\r\n"
			padding := []byte("stored")
			scratch := append(make([]byte, 0, 64), padding...)
			src := []byte(tc.wire + next)
			h, n, lines, err := scanMessageHeader(src, &scratch)
			if err != nil || n != len(tc.wire) || lines != tc.lines {
				t.Fatalf("scan = %d bytes, %d lines, %v, want %d bytes and %d lines", n, lines, err, len(tc.wire), tc.lines)
			}
			requirePrivateMessageHeader(t, h, "X-Trace", tc.value, messageHeaderGeneric)
			if !bytes.HasPrefix(scratch, padding) || string(src) != tc.wire+next {
				t.Fatalf("folded scan changed previous storage or input: scratch %q, src %q", scratch, src)
			}
			following, consumed, _, err := scanMessageHeader(src[n:], &scratch)
			if err != nil || consumed != len(next) {
				t.Fatalf("scan following row = %d, %v", consumed, err)
			}
			requirePrivateMessageHeader(t, following, "X-Next", "untouched", messageHeaderGeneric)
			requirePrivateMessageHeader(t, h, "X-Trace", tc.value, messageHeaderGeneric)
		})
	}
}

func TestPrivateMessageHeaderStandaloneExtent(t *testing.T) {
	for _, tc := range []struct {
		wire, adjacent, value string
	}{
		{" \talpha, beta\r\n", "X-Other: elsewhere\r\n", "alpha, beta"},
		{"unclosed by design \t", "\r\n joined outside the counted value\r\n", "unclosed by design \t"},
		{"alpha\r\n\tbeta\r\n", "X-Other: elsewhere\r\n", "alpha beta"},
		{"\r\n", "X-Other: elsewhere\r\n", ""},
		{"", "X-Other: elsewhere\r\n", ""},
	} {
		for _, clipped := range []bool{false, true} {
			const prefix = "!"
			src := []byte(prefix + tc.wire + tc.adjacent)
			end := len(prefix) + len(tc.wire)
			valueSpan := src[len(prefix):end]
			if clipped {
				valueSpan = src[len(prefix):end:end]
			}
			h, n, err := parseMessageHeaderValue([]byte("X-Value"), valueSpan)
			if err != nil || n != len(tc.wire) {
				t.Fatalf("standalone %q clipped %t: consumed %d, %v, want %d", tc.wire, clipped, n, err, len(tc.wire))
			}
			requirePrivateMessageHeader(t, h, "X-Value", tc.value, messageHeaderGeneric)
			if string(src) != prefix+tc.wire+tc.adjacent {
				t.Fatalf("standalone input changed to %q", src)
			}
		}
	}
}

func TestPrivateMessageHeaderMalformedExtent(t *testing.T) {
	const following = "X-After: present\r\n"
	for _, tc := range []struct {
		label, wire string
		lines       int
	}{
		{"missing colon and continuation", "Missing colon\r\n \tcontinuation\r\n", 2},
		{"invalid name", "x(bad): value\r\n", 1},
		{"missing name", ": value\r\n", 1},
		{"invalid value byte", "X-Value: bad\x00value\r\n", 1},
		{"bare LF within physical line", "X-Value: first\nsecond\r\n", 1},
		{"bare CR within physical line", "X-Value: first\rsecond\r\n", 1},
	} {
		t.Run(tc.label, func(t *testing.T) {
			src := []byte(tc.wire + following)
			h, consumed, lines, err := scanMessageHeader(src, nil)
			if err == nil || consumed != len(tc.wire) || lines != tc.lines || len(h.value) != 0 {
				t.Fatalf("invalid scan = value %q, extent %d, lines %d, error %v", h.value, consumed, lines, err)
			}
			h, n, _, err := scanMessageHeader(src[consumed:], nil)
			if err != nil || n != len(following) {
				t.Fatalf("scan after malformed row = %d, %v", n, err)
			}
			requirePrivateMessageHeader(t, h, "X-After", "present", messageHeaderGeneric)
		})
	}
	for _, partial := range []string{"X-Value: span", "X-Value: span\r", "X-Value: span\n", "X-Value: span\r\n followed by an unterminated continuation"} {
		h, n, _, err := scanMessageHeader([]byte(partial), nil)
		if err == nil || n != 0 || len(h.value) != 0 {
			t.Fatalf("unterminated scan %q = value %q, extent %d, error %v", partial, h.value, n, err)
		}
	}
	for _, invalid := range []string{"first\r", "first\n", "first\x00", "first\r\n \tbad\x00"} {
		h, _, err := parseMessageHeaderValue([]byte("X-Value"), []byte(invalid))
		if err == nil || len(h.value) != 0 {
			t.Fatalf("invalid standalone span %q = value %q, error %v", invalid, h.value, err)
		}
	}
}

func TestPrivateMessageHeaderGenericFallbackAndEntityNames(t *testing.T) {
	inputs := []struct {
		name, value string
		kind        messageHeaderKind
	}{
		{"X-Extension", "one;flag, two", messageHeaderGeneric},
		{"Proxy-Require", "foo, bar", messageHeaderGeneric},
		{"Accept-Encoding", "gzip, identity", messageHeaderGeneric},
		{"Accept-Language", "en, fr", messageHeaderGeneric},
		{"Content-Encoding", "gzip, identity", messageHeaderGeneric},
		{"e", "gzip, identity", messageHeaderGeneric},
		{"Allow-Events", "presence, dialog", messageHeaderAllowEvents},
		{"u", "presence, dialog", messageHeaderAllowEvents},
		{"Event", "presence", messageHeaderEvent},
		{"o", "presence", messageHeaderEvent},
		{"Subscription-State", "active", messageHeaderSubscriptionState},
		{"Content-Type", "application/octet-stream;profile=data", messageHeaderContentType},
		{"content-TYPE", "application/octet-stream;profile=data", messageHeaderContentType},
		{"c", "application/octet-stream;profile=data", messageHeaderContentType},
		{"C", "application/octet-stream;profile=data", messageHeaderContentType},
		{"Content-Length", "003", messageHeaderContentLength},
		{"content-LENGTH", "003", messageHeaderContentLength},
		{"l", "003", messageHeaderContentLength},
		{"L", "003", messageHeaderContentLength},
	}
	for _, tc := range inputs {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.name + ": " + tc.value + "\r\n")
			h, n, _, err := scanMessageHeader(src, nil)
			if err != nil || n != len(src) {
				t.Fatalf("scan = %d, %v", n, err)
			}
			requirePrivateMessageHeader(t, h, tc.name, tc.value, tc.kind)
		})
	}
}

func TestPrivateMessageHeaderBorrowAndClone(t *testing.T) {
	nameBacking := []byte("X-Copied>")
	valueBacking := []byte("one, two>")
	h, err := borrowMessageHeader(nameBacking[:len(nameBacking)-1], valueBacking[:len(valueBacking)-1])
	if err != nil {
		t.Fatal(err)
	}
	requirePrivateMessageHeader(t, h, "X-Copied", "one, two", messageHeaderGeneric)
	shallow := h
	if &shallow.name[0] != &nameBacking[0] || &shallow.value[0] != &valueBacking[0] {
		t.Fatal("borrowing or shallow copy did not preserve the dependent storage")
	}
	deep := h.clone()
	if &deep.name[0] == &h.name[0] || &deep.value[0] == &h.value[0] {
		t.Fatal("deep copy still depends on borrowed storage")
	}
	clear(nameBacking[:len(nameBacking)-1])
	clear(valueBacking[:len(valueBacking)-1])
	requirePrivateMessageHeader(t, deep, "X-Copied", "one, two", messageHeaderGeneric)
	if nameBacking[len(nameBacking)-1] != '>' || valueBacking[len(valueBacking)-1] != '>' {
		t.Fatal("operation changed the guard after borrowed data")
	}
	for _, value := range []string{"first\r\nsecond", "first\r\n second", "first\x00second"} {
		h, err := borrowMessageHeader([]byte("X-Copied"), []byte(value))
		if err == nil || len(h.value) != 0 {
			t.Fatalf("borrow unnormalized value %q = %q, %v", value, h.value, err)
		}
	}
}

func requirePrivateMessageHeader(t *testing.T, h messageHeader, name, value string, kind messageHeaderKind) {
	t.Helper()
	if string(h.name) != name || string(h.value) != value || h.kind != kind {
		t.Fatalf("row = (%q, %q, %d), want (%q, %q, %d)", h.name, h.value, h.kind, name, value, kind)
	}
	if cap(h.name) != len(h.name) || cap(h.value) != len(h.value) {
		t.Fatalf("name and value capacities = %d and %d, want exact lengths %d and %d", cap(h.name), cap(h.value), len(h.name), len(h.value))
	}
}

func FuzzPrivateMessageHeaderCounted(f *testing.F) {
	f.Add([]byte("X-Row: first\r\n\tsecond\r\nX-Next: untouched\r\n"), uint16(25))
	f.Add([]byte("X-Row: first\r\n\tsecond\r\n"), uint16(23))
	f.Add([]byte("missing colon\r\n"), uint16(15))
	f.Add([]byte("X-Row: a\x00b\r\n"), uint16(12))
	f.Add([]byte("X-Row: partial\r"), uint16(15))
	f.Add([]byte{}, uint16(0))
	f.Fuzz(func(t *testing.T, data []byte, count uint16) {
		if len(data) > 4096 {
			return
		}
		counted := min(int(count), len(data))
		backing := make([]byte, len(data)+2)
		backing[0], backing[len(backing)-1] = '!', '>'
		copy(backing[1:], data)
		end := 1 + counted
		for _, clipped := range []bool{false, true} {
			src := backing[1:end]
			if clipped {
				src = backing[1:end:end]
			}
			scratch := make([]byte, 0, 32)
			row, n, lines, err := scanMessageHeader(src, &scratch)
			if n < 0 || n > counted || (n == 0 && (err == nil || lines != 0)) {
				t.Fatalf("scan %d bytes = consumed %d, lines %d, %v", counted, n, lines, err)
			}
			if n > 0 && (!bytes.HasSuffix(src[:n], []byte("\r\n")) || lines != bytes.Count(src[:n], []byte("\r\n"))) {
				t.Fatalf("scan consumed %d bytes and %d lines, prefix %q", n, lines, src[:n])
			}
			if err == nil && (cap(row.name) != len(row.name) || cap(row.value) != len(row.value) ||
				bytes.ContainsAny(row.value, "\r\n")) {
				t.Fatalf("scan returned invalid counted row (%q, %q)", row.name, row.value)
			}
			if !bytes.Equal(backing[1:len(backing)-1], data) || backing[0] != '!' || backing[len(backing)-1] != '>' {
				t.Fatal("scan changed input or a guard")
			}
		}
	})
}
