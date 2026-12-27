package sip

import (
	"bytes"
	"errors"
	"io"
	"math"
	"strconv"
	"testing"
)

func TestPrivateMessageWriteGeneratedEnvelopes(t *testing.T) {
	const generic = "X-First: a, b\r\nx-first: c\r\n"
	const data = "A\x00B\x00"
	for _, tc := range []struct {
		name, inputStart, wireStart string
		media, body                 string
		withRows                    bool
	}{
		{"empty request", "OPTIONS sip:alice@example.net Sip/2.0", "OPTIONS sip:alice@example.net SIP/2.0", "", "", false},
		{"empty response with explicit empty reason", "sip/2.0 200 ", "SIP/2.0 200 ", "", "", true},
		{"binary request", "Team.Sync sip:alice@example.net sIp/2.0", "Team.Sync sip:alice@example.net SIP/2.0", "application/octet-stream;profile=sample", data, true},
		{"binary response", "sip/2.0 200 Accepted here", "SIP/2.0 200 Accepted here", "application/octet-stream", data, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := requireMessageWriteStart(t, tc.inputStart)
			var rows []messageHeader
			canonicRows := ""
			if tc.withRows {
				rows = requireMessageWriteRows(t, "X-First", "a, b", "x-first", "c")
				canonicRows = generic
			}
			body := messageWireBody{content: []byte(tc.body)}
			if tc.media != "" {
				body.media = requireMessageWriteMedia(t, tc.media)
				canonicRows += "Content-Type: " + tc.media + "\r\n"
			}
			want := tc.wireStart + "\r\n" + canonicRows + "Content-Length: " + strconv.Itoa(len(tc.body)) + "\r\n\r\n" + tc.body
			capacity, err := requiredMessageCapacity(&start, rows, body)
			if err != nil || capacity < len(want) {
				t.Fatalf("capacity = (%d, %v), want a successful bound for %d octets", capacity, err, len(want))
			}
			written := requireGuardedMessageWrite(t, capacity, &start, rows, body, want, true)
			reparsed := requireReparsedMessageWrite(t, written)
			if string(reparsed.start.method) != string(start.method) || reparsed.start.status != start.status ||
				string(reparsed.start.reason) != string(start.reason) || string(reparsed.payload) != tc.body {
				t.Fatalf("reparsed envelope lost start-line fields or binary body: %+v", reparsed)
			}
			if tc.withRows && (len(reparsed.rows) < 2 || string(reparsed.rows[0].name) != "X-First" ||
				string(reparsed.rows[0].value) != "a, b" || string(reparsed.rows[1].name) != "x-first" ||
				string(reparsed.rows[1].value) != "c") {
				t.Fatalf("reparsed generic order and spelling = %+v", reparsed.rows)
			}
			if tc.media != "" {
				parsedTarget, originalTarget := reparsed.start.targetURI(), start.targetURI()
				if string(reparsed.media.major) != "application" || string(reparsed.media.subtype) != "octet-stream" ||
					parsedTarget.scheme() != originalTarget.scheme() {
					t.Fatalf("reparsed media or request scheme changed: %+v", reparsed)
				}
				if tc.media == "application/octet-stream;profile=sample" {
					params := reparsed.media.parameters
					if len(params) != 1 || string(params[0].name) != "profile" || string(params[0].value) != "sample" {
						t.Fatalf("reparsed media parameters = %+v", params)
					}
				}
			}
			if string(body.content) != tc.body {
				t.Fatal("writing changed the body source")
			}
		})
	}
}

func TestPrivateMessageWriteExplicitEntityMetadata(t *testing.T) {
	const request = "OPTIONS sip:alice@example.net SIP/2.0"
	const binary = "A\x00B\x00"
	for _, tc := range []struct {
		name, typedMedia string
	}{
		{"caller type supplies absent body media", ""},
		{"caller type agrees with body media", "application/octet-stream;profile=sample"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := requireMessageWriteStart(t, request)
			rows := requireMessageWriteRows(t, "X-Before", "one", "C", "Application/Octet-Stream;Profile=sample", "X-After", "two", "l", "0004")
			body := messageWireBody{content: []byte(binary)}
			if tc.typedMedia != "" {
				body.media = requireMessageWriteMedia(t, tc.typedMedia)
			}
			const wire = request + "\r\nX-Before: one\r\nC: Application/Octet-Stream;Profile=sample\r\nX-After: two\r\nl: 0004\r\n\r\n" + binary
			capacity, err := requiredMessageCapacity(&start, rows, body)
			if err != nil || capacity < len(wire) {
				t.Fatalf("capacity = (%d, %v), need at least %d", capacity, err, len(wire))
			}
			written := requireGuardedMessageWrite(t, capacity, &start, rows, body, wire, true)
			reparsed := requireReparsedMessageWrite(t, written)
			if len(reparsed.rows) != len(rows) || reparsed.rows[1].kind != messageHeaderContentType ||
				reparsed.rows[3].kind != messageHeaderContentLength || string(reparsed.payload) != binary {
				t.Fatalf("explicit metadata was not preserved as one occurrence each: %+v", reparsed)
			}
		})
	}
}

func TestPrivateMessageWriteTrimsOnlyExplicitEntityTrailingWhitespace(t *testing.T) {
	const line = "OPTIONS sip:alice@example.net SIP/2.0"
	const content = "A\x00B\x00"
	const mediaValue = "Application/Octet-Stream \t; Profile = \"sample value \""
	const lengthValue = "0004"
	const genericValue = "ordinary \t "
	const entityTrailing = " \t "
	start := requireMessageWriteStart(t, line)
	rows := requireMessageWriteRows(t, "c", mediaValue+entityTrailing, "X-Example", genericValue, "l", lengthValue+entityTrailing)
	body := messageWireBody{content: []byte(content)}
	const want = line + "\r\nc: " + mediaValue + "\r\nX-Example: " + genericValue + "\r\nl: " + lengthValue + "\r\n\r\n" + content

	capacity, err := requiredMessageCapacity(&start, rows, body)
	if err != nil || capacity != len(want) {
		t.Fatalf("capacity = (%d, %v), want exactly %d after trimming terminal entity whitespace", capacity, err, len(want))
	}
	requireGuardedMessageWrite(t, capacity, &start, rows, body, want, true)
	if string(rows[0].value) != mediaValue+entityTrailing || string(rows[1].value) != genericValue ||
		string(rows[2].value) != lengthValue+entityTrailing {
		t.Fatal("sizing or writing modified caller-owned header values")
	}
}

func TestPrivateMessageWriteRejectsInconsistentEntityMetadata(t *testing.T) {
	start := requireMessageWriteStart(t, "OPTIONS sip:alice@example.net SIP/2.0")
	media := requireMessageWriteMedia(t, "application/octet-stream;profile=sample")
	for _, tc := range []struct {
		name  string
		pairs []string
	}{
		{"duplicate long and compact type", []string{"Content-Type", "application/octet-stream;profile=sample", "c", "application/octet-stream;profile=sample"}},
		{"duplicate long and compact length", []string{"l", "4", "CONTENT-LENGTH", "4"}},
		{"length differs from counted body", []string{"l", "3"}},
		{"malformed explicit length", []string{"Content-Length", "4x"}},
		{"signed explicit length", []string{"l", "-4"}},
		{"malformed explicit type", []string{"c", "application"}},
		{"media subtype mismatch", []string{"c", "text/plain;profile=sample"}},
		{"media parameter mismatch", []string{"Content-Type", "application/octet-stream;profile=other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := requireMessageWriteRows(t, tc.pairs...)
			body := messageWireBody{media: media, content: []byte("A\x00B\x00")}
			if n, err := requiredMessageCapacity(&start, rows, body); err == nil || n != 0 {
				t.Errorf("size query accepted inconsistent metadata: (%d, %v)", n, err)
			}
			backing := guardedMessageWriteBytes(160)
			dst := backing[1:161]
			if n, err := writeMessageEnvelope(dst, &start, rows, body); n != 0 || err == nil {
				t.Errorf("wire writer accepted inconsistent metadata: (%d, %v)", n, err)
			}
			requireMessageWriteGuards(t, backing, len(dst))
		})
	}
}

func TestPrivateMessageWriteRejectsMetadataBeforeApplicationWriter(t *testing.T) {
	start := requireMessageWriteStart(t, "OPTIONS sip:alice@example.net SIP/2.0")
	const repeated = "application/octet-stream;profile=first;PROFILE=last"
	structured := messageMediaType{
		major: []byte("application"), subtype: []byte("octet-stream"),
		parameters: []messageMediaParameter{
			{name: []byte("profile"), value: []byte("first")},
			{name: []byte("PROFILE"), value: []byte("last")},
		},
	}
	for _, tc := range []struct {
		name  string
		pairs []string
		media messageMediaType
	}{
		{name: "duplicate parameter name in long Content-Type", pairs: []string{"Content-Type", repeated}},
		{name: "duplicate parameter name in compact Content-Type", pairs: []string{"c", repeated}},
		{name: "duplicate parameter name in structured media", media: structured},
		{name: "positive explicit Content-Length with no type", pairs: []string{"Content-Length", "3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := requireMessageWriteRows(t, tc.pairs...)
			calls := 0
			body := messageWireBody{
				media: tc.media, maxBytes: 3, hasMaxBytes: true,
				write: func(dst []byte) (int, error) {
					calls++
					return copy(dst, "ABC"), nil
				},
			}
			if n, err := requiredMessageCapacity(&start, rows, body); err == nil || n != 0 || calls != 0 {
				t.Errorf("size query = (%d, %v), application calls = %d, want rejection without calls", n, err, calls)
			}
			const extent = 160
			backing := guardedMessageWriteBytes(extent)
			if n, err := writeMessageEnvelope(backing[1:1+extent:1+extent], &start, rows, body); n != 0 || err == nil || calls != 0 {
				t.Errorf("write = (%d, %v), application calls = %d, want rejection without calls", n, err, calls)
			}
			if !bytes.Equal(backing, guardedMessageWriteBytes(extent)) {
				t.Error("metadata validation changed destination bytes before returning an error")
			}
		})
	}
}

func TestPrivateMessageWriteDuplicateMediaParametersRemainInspectableAfterParse(t *testing.T) {
	const value = "application/octet-stream;profile=first;format=raw;PROFILE=\"last value\""
	for _, name := range []string{"Content-Type", "c"} {
		t.Run(name, func(t *testing.T) {
			const payload = "A\x00"
			src := []byte("SIP/2.0 200 OK\r\n" + name + ": " + value + "\r\nl: 2\r\n\r\n" + payload)
			parsed := requireReparsedMessageWrite(t, src[:len(src):len(src)])
			if string(parsed.payload) != payload || len(parsed.rows) != 2 || string(parsed.rows[0].name) != name ||
				string(parsed.rows[0].value) != value || string(parsed.media.major) != "application" ||
				string(parsed.media.subtype) != "octet-stream" {
				t.Fatalf("structural parse discarded the body or Content-Type: %+v", parsed)
			}
			want := [][2]string{{"profile", "first"}, {"format", "raw"}, {"PROFILE", "last value"}}
			if len(parsed.media.parameters) != len(want) {
				t.Fatalf("parsed media parameters = %+v, want %d", parsed.media.parameters, len(want))
			}
			for i, parameter := range parsed.media.parameters {
				if string(parameter.name) != want[i][0] || string(parameter.value) != want[i][1] {
					t.Errorf("parameter %d = (%q, %q), want %q", i, parameter.name, parameter.value, want[i])
				}
			}
		})
	}
}

func TestPrivateMessageWriteShortBufferAndBuiltInRetry(t *testing.T) {
	const line = "SIP/2.0 200 Accepted here"
	const content = "A\x00B\x00"
	const wire = line + "\r\nX-Example: test\r\nContent-Type: application/octet-stream\r\nContent-Length: 4\r\n\r\n" + content
	start := requireMessageWriteStart(t, line)
	rows := requireMessageWriteRows(t, "X-Example", "test")
	body := messageWireBody{media: requireMessageWriteMedia(t, "application/octet-stream"), content: []byte(content)}
	for _, limit := range []int{0, 1, len(line) + 1, len(wire) - 1} {
		backing := guardedMessageWriteBytes(len(wire) + 7)
		dst := backing[1 : 1+limit]
		if n, err := writeMessageEnvelope(dst, &start, rows, body); n != 0 || !errors.Is(err, io.ErrShortBuffer) {
			t.Fatalf("short write with %d octets = (%d, %v), want zero and io.ErrShortBuffer", limit, n, err)
		}
		requireMessageWriteGuards(t, backing, limit)
	}
	size, err := requiredMessageCapacity(&start, rows, body)
	if err != nil || size < len(wire) {
		t.Fatalf("capacity after short writes = (%d, %v)", size, err)
	}
	requireGuardedMessageWrite(t, size, &start, rows, body, wire, true)
	if string(body.content) != content || string(rows[0].name) != "X-Example" || string(rows[0].value) != "test" {
		t.Fatal("short write or retry changed the input body or header")
	}
}

func TestPrivateMessageWriteApplicationSizingAndCompaction(t *testing.T) {
	const response = "SIP/2.0 200 Accepted here"
	const prefix = response + "\r\nContent-Type: application/octet-stream\r\nContent-Length: "
	start := requireMessageWriteStart(t, response)
	media := requireMessageWriteMedia(t, "application/octet-stream")
	for _, tc := range []struct {
		name, content string
		maximum       int
		known         bool
	}{
		{"known bound exceeding actual count", "A\x00B\x00", 128, true},
		{"known zero bound", "", 0, true},
		{"zero count below a nonzero bound", "", 128, true},
		{"unknown bound still permits one write", "A\x00B\x00\x00", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			body := messageWireBody{
				media: media, maxBytes: tc.maximum, hasMaxBytes: tc.known,
				write: func(dst []byte) (int, error) {
					calls++
					if cap(dst) != len(dst) || (tc.known && len(dst) != tc.maximum) || len(dst) < len(tc.content) {
						t.Errorf("body writer extent = len %d cap %d, known bound %t max %d", len(dst), cap(dst), tc.known, tc.maximum)
					}
					return copy(dst, tc.content), nil
				},
			}
			want := prefix + strconv.Itoa(len(tc.content)) + "\r\n\r\n" + tc.content
			capacity, err := requiredMessageCapacity(&start, nil, body)
			if calls != 0 {
				t.Fatalf("required capacity called application writer %d times", calls)
			}
			if tc.known {
				if err != nil || capacity < len(want) {
					t.Fatalf("known required capacity = (%d, %v), want enough for wire and workspace", capacity, err)
				}
			} else {
				if capacity != 0 || !errors.Is(err, errMessageSizeUnavailable) || errors.Is(err, errMessageSizeOverflow) {
					t.Fatalf("unknown required capacity = (%d, %v), want size unavailable", capacity, err)
				}
				capacity = len(want) + 32
			}
			requireGuardedMessageWrite(t, capacity, &start, nil, body, want, false)
			if calls != 1 {
				t.Fatalf("application writer called %d times, want exactly one", calls)
			}
		})
	}
}

func TestPrivateMessageWriteApplicationClipsToAvailableWorkspace(t *testing.T) {
	const line = "SIP/2.0 200 Accepted here"
	const prefix = line + "\r\nContent-Type: application/octet-stream\r\nContent-Length: "
	const entity = "A\x00B\x00"
	const wire = prefix + "4\r\n\r\n" + entity
	start := requireMessageWriteStart(t, line)
	calls := 0
	body := messageWireBody{
		media: requireMessageWriteMedia(t, "application/octet-stream"), maxBytes: 128, hasMaxBytes: true,
		write: func(dst []byte) (int, error) {
			calls++
			if len(dst) != len(entity) || cap(dst) != len(entity) {
				t.Errorf("small existing destination exposed len %d cap %d, want four writable body bytes", len(dst), cap(dst))
			}
			return copy(dst, entity), nil
		},
	}
	// Reserve three decimal digits for the declared bound of 128, while
	// leaving only the four octets the callback actually needs.
	available := len(wire) + len("128") - len("4")
	requireGuardedMessageWrite(t, available, &start, nil, body, wire, false)
	if calls != 1 {
		t.Fatalf("bounded write into existing storage invoked the callback %d times", calls)
	}
}

func TestPrivateMessageWriteApplicationExplicitLength(t *testing.T) {
	const request = "OPTIONS sip:alice@example.net SIP/2.0"
	const wire = request + "\r\nc: application/octet-stream\r\nl: 003\r\n\r\nA\x00\x00"
	start := requireMessageWriteStart(t, request)
	rows := requireMessageWriteRows(t, "c", "application/octet-stream", "l", "003")
	calls := 0
	body := messageWireBody{
		maxBytes: 64, hasMaxBytes: true,
		write: func(dst []byte) (int, error) {
			calls++
			if len(dst) != 3 || cap(dst) != 3 {
				t.Errorf("explicit content length gave writer len %d cap %d, want 3", len(dst), cap(dst))
			}
			return copy(dst, "A\x00\x00"), nil
		},
	}

	short := guardedMessageWriteBytes(len(wire) + 6)
	limit := len(wire) - 1
	n, err := writeMessageEnvelope(short[1:1+limit], &start, rows, body)
	if n != 0 || !errors.Is(err, io.ErrShortBuffer) || calls != 0 {
		t.Fatalf("short application write = (%d, %v), calls %d, want capacity error before callback", n, err, calls)
	}
	requireMessageWriteGuards(t, short, limit)

	capacity, err := requiredMessageCapacity(&start, rows, body)
	if err != nil || capacity < len(wire) || calls != 0 {
		t.Fatalf("explicit application sizing = (%d, %v), writer calls %d", capacity, err, calls)
	}
	requireGuardedMessageWrite(t, capacity, &start, rows, body, wire, false)
	if calls != 1 {
		t.Fatalf("application writer called %d times after successful write", calls)
	}
}

func TestPrivateMessageWriteApplicationInvalidCountAndError(t *testing.T) {
	start := requireMessageWriteStart(t, "SIP/2.0 200 OK")
	media := requireMessageWriteMedia(t, "application/octet-stream")
	appErr := errors.New("fixture body writer failure")
	for _, tc := range []struct {
		name           string
		rows           []messageHeader
		report         func(int) int
		reportedError  error
		maximum        int
		known          bool
		availableBytes int
	}{
		{"negative count", nil, func(int) int { return -1 }, nil, 12, true, 200},
		{"larger than declared maximum", nil, func(int) int { return 5 }, nil, 4, true, 200},
		{"larger than offered destination", nil, func(n int) int { return n + 1 }, nil, 0, false, 130},
		{"far larger count is rejected before slicing", nil, func(int) int { return math.MaxInt }, nil, 0, false, 130},
		{"caller length differs from actual count", requireMessageWriteRows(t, "l", "3"), func(int) int { return 2 }, nil, 12, true, 200},
		{"application error retained even with nonzero count", nil, func(int) int { return 1 }, appErr, 12, true, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			body := messageWireBody{
				media: media, maxBytes: tc.maximum, hasMaxBytes: tc.known,
				write: func(dst []byte) (int, error) {
					calls++
					if cap(dst) != len(dst) {
						t.Errorf("callback can extend beyond counted buffer: len %d cap %d", len(dst), cap(dst))
					}
					if len(dst) > 0 {
						dst[0] = 'A'
					}
					return tc.report(len(dst)), tc.reportedError
				},
			}
			backing := guardedMessageWriteBytes(tc.availableBytes + 8)
			dst := backing[1 : 1+tc.availableBytes]
			n, err := writeMessageEnvelope(dst, &start, tc.rows, body)
			if n != 0 || err == nil || calls != 1 || (tc.reportedError != nil && !errors.Is(err, tc.reportedError)) {
				t.Fatalf("application write failure = (%d, %v), callback calls %d", n, err, calls)
			}
			requireMessageWriteGuards(t, backing, len(dst))
		})
	}
}

func TestPrivateMessageWriteCapacityOverflowDoesNotCallApplication(t *testing.T) {
	start := requireMessageWriteStart(t, "OPTIONS sip:alice@example.net SIP/2.0")
	calls := 0
	body := messageWireBody{
		media: requireMessageWriteMedia(t, "application/octet-stream"), maxBytes: math.MaxInt, hasMaxBytes: true,
		write: func([]byte) (int, error) {
			calls++
			return 0, nil
		},
	}
	capacity, err := requiredMessageCapacity(&start, nil, body)
	if capacity != 0 || !errors.Is(err, errMessageSizeOverflow) || errors.Is(err, errMessageSizeUnavailable) || calls != 0 {
		t.Fatalf("overflowing size query = (%d, %v), writer calls %d", capacity, err, calls)
	}
}

func requireMessageWriteStart(t *testing.T, line string) messageStartLine {
	t.Helper()
	var start messageStartLine
	if err := parseMessageStartLine([]byte(line), &start); err != nil {
		t.Fatalf("invalid start-line fixture %q: %v", line, err)
	}
	return start
}

func requireMessageWriteRows(t *testing.T, pairs ...string) []messageHeader {
	t.Helper()
	if len(pairs)%2 != 0 {
		t.Fatal("header fixture does not contain name/value pairs")
	}
	rows := make([]messageHeader, 0, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		row, err := borrowMessageHeader([]byte(pairs[i]), []byte(pairs[i+1]))
		if err != nil {
			t.Fatalf("invalid generic header fixture %q: %v", pairs[i], err)
		}
		rows = append(rows, row)
	}
	return rows
}

func requireMessageWriteMedia(t *testing.T, value string) messageMediaType {
	t.Helper()
	media, err := parseMessageMediaType([]byte(value))
	if err != nil {
		t.Fatalf("invalid media fixture %q: %v", value, err)
	}
	return media
}

const messageWriteGuard = byte(0xB7)

func guardedMessageWriteBytes(length int) []byte {
	return bytes.Repeat([]byte{messageWriteGuard}, length+2)
}

func requireMessageWriteGuards(t *testing.T, backing []byte, writtenLength int) {
	t.Helper()
	suffix := backing[1+writtenLength:]
	if backing[0] != messageWriteGuard || !bytes.Equal(suffix, bytes.Repeat([]byte{messageWriteGuard}, len(suffix))) {
		t.Fatalf("wire writer touched bytes outside the supplied extent of %d bytes: %x", writtenLength, backing)
	}
}

func requireGuardedMessageWrite(t *testing.T, capacity int, start *messageStartLine, rows []messageHeader, body messageWireBody, want string, protectBuiltInSuffix bool) []byte {
	t.Helper()
	backing := guardedMessageWriteBytes(capacity + 5)
	dst := backing[1 : 1+capacity]
	count, err := writeMessageEnvelope(dst, start, rows, body)
	if err != nil || count != len(want) || count > len(dst) {
		t.Fatalf("wire write = (%d, %v), want %d successful octets with capacity %d", count, err, len(want), capacity)
	}
	if string(dst[:count]) != want {
		t.Fatalf("wire bytes = %q, want %q", dst[:count], want)
	}
	if protectBuiltInSuffix {
		// Built-in bodies do not need workspace beyond the encoded bytes.
		requireMessageWriteGuards(t, backing, count)
	} else {
		// Application output may have used temporary workspace inside dst.
		requireMessageWriteGuards(t, backing, len(dst))
	}
	return dst[:count:count]
}

func requireReparsedMessageWrite(t *testing.T, src []byte) messageEnvelope {
	t.Helper()
	var envelope messageEnvelope
	var folded []byte
	if failure := envelope.parse(src, &folded, nil); failure != nil {
		t.Fatalf("could not parse counted writer output at %d:%d: %v", failure.line, failure.column, failure.cause)
	}
	return envelope
}
