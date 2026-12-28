package sip_test

import (
	"bytes"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

const frameTestStart = "OPTIONS sip:alice@example.net SIP/2.0\r\n"

func requireFramingFailure(t *testing.T, n int, err error, kind sip.FrameErrorKind) {
	t.Helper()
	var frameErr *sip.FrameError
	if n != 0 || !errors.As(err, &frameErr) || frameErr.Kind != kind {
		t.Fatalf("frame = %d, %v; want zero and error kind %v", n, err, kind)
	}
}

func TestFrameLengthStreamEverySplitAndAdjacentFrames(t *testing.T) {
	const preamble = "\r\n\r\n"
	const firstHeader = frameTestStart + "c: application/octet-stream\r\nL: 5\r\n\r\n"
	const firstBody = "A\x00\r\n\x00"
	const first = firstHeader + firstBody
	const second = "SIP/2.0 204 Empty\r\nContent-Length: 0\r\n\r\n"
	const wire = preamble + first + second
	storage := []byte(wire)
	src := storage[len(preamble):]
	limits := sip.Limits{MaxHeaderBytes: len(firstHeader), MaxMessageBytes: len(first)}
	for split := range len(first) {
		for _, prefix := range [][]byte{src[:split], src[:split:split]} {
			n, err := sip.FrameLength(prefix, sip.FramingStream, limits)
			var frameErr *sip.FrameError
			if n != 0 || !errors.As(err, &frameErr) || frameErr.Kind != sip.FrameIncomplete {
				t.Fatalf("split %d cap %d: frame = %d, %v; want incomplete", split, cap(prefix), n, err)
			}
		}
	}
	for _, frame := range [][]byte{src[:len(first):len(first)], src} {
		n, err := sip.FrameLength(frame, sip.FramingStream, limits)
		if err != nil || n != len(first) {
			t.Fatalf("frame = %d, %v; want %d", n, err, len(first))
		}
		m, err := sip.Parse(frame[:n:n])
		if err != nil || m.Body() == nil || string(m.Body().Bytes()) != firstBody {
			t.Fatalf("selected frame lost its binary body: %v", err)
		}
	}
	next := src[len(first):]
	n, err := sip.FrameLength(next, sip.FramingStream, limits)
	if err != nil || n != len(second) {
		t.Fatalf("adjacent frame = %d, %v; want %d", n, err, len(second))
	}
	m, err := sip.Parse(next[:n:n])
	if err != nil || m.StatusCode() != 204 || m.Body() != nil {
		t.Fatalf("adjacent response parse = %v, %v", m, err)
	}
	if string(storage) != wire {
		t.Fatal("framing or parsing changed the preamble, frame, or adjacent input")
	}
}

func TestFrameLengthStreamHeaderGrammar(t *testing.T) {
	const fakeLength = "X-Note: Content-Length: 0\r\n\tContent-Length: 0\r\n"
	for _, tt := range []struct {
		name, headers, body string
	}{
		{"canonical", "Content-Length: 2\r\n", "ok"},
		{"compact and leading zeroes", "l: 0002\r\n", "ok"},
		{"alias case and separator whitespace", "L\t : \t02\r\n", "ok"},
		{"fold before digits", "CoNtEnT-LeNgTh:\r\n \t 2\r\n", "ok"},
		{"ignore lookalike names", "X-Content-Length: 9999\r\nContent-Length-Other: 9999\r\nl: 2\r\n", "ok"},
		{"ignore generic value and continuation", fakeLength + "Content-Length: 2\r\n", "ok"},
		{"stop at separator", "Content-Length: 20\r\n", "Content-Length: 0\r\n\x00"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			message := frameTestStart + tt.headers + "\r\n" + tt.body
			input := []byte(message + "more")
			n, err := sip.FrameLength(input, sip.FramingStream, sip.Limits{})
			if n != len(message) || err != nil || string(input) != message+"more" {
				t.Fatalf("frame = %d, %v; want %d with unchanged input", n, err, len(message))
			}
		})
	}
}

func TestFrameLengthStreamFailureKinds(t *testing.T) {
	for _, tt := range []struct {
		name, headers string
		kind          sip.FrameErrorKind
	}{
		{"absent", "X-Other: value\r\n", sip.FrameMissingLength},
		{"hidden in continuation", "X-Other: first\r\n\tContent-Length: 2\r\n", sip.FrameMissingLength},
		{"nonnumeric", "Content-Length: abc\r\n", sip.FrameInvalidLength},
		{"empty", "Content-Length:\r\n", sip.FrameInvalidLength},
		{"signed", "Content-Length: +2\r\n", sip.FrameInvalidLength},
		{"negative", "Content-Length: -2\r\n", sip.FrameInvalidLength},
		{"decimal point", "Content-Length: 2.0\r\n", sip.FrameInvalidLength},
		{"trailing data", "Content-Length: 2junk\r\n", sip.FrameInvalidLength},
		{"comma list", "Content-Length: 2, 2\r\n", sip.FrameInvalidLength},
		{"trailing horizontal whitespace", "l: 2 \t\r\n", sip.FrameInvalidLength},
		{"horizontal whitespace before predigit fold", "l: \r\n 2\r\n", sip.FrameInvalidLength},
		{"multiple predigit folds", "l:\r\n \r\n\t2\r\n", sip.FrameInvalidLength},
		{"fold after digits", "l: 2\r\n \r\n", sip.FrameInvalidLength},
		{"fold splitting digits", "Content-Length: 1\r\n\t2\r\n", sip.FrameInvalidLength},
		{"duplicate canonical", "Content-Length: 2\r\ncontent-length: 2\r\n", sip.FrameInvalidLength},
		{"duplicate alias", "Content-Length: 2\r\nL: 2\r\n", sip.FrameInvalidLength},
		{"beyond default budget", "l: 1048576\r\n", sip.FrameTooLarge},
		{"integer overflow", "l: 999999999999999999999999999999\r\n", sip.FrameTooLarge},
		{"oversized and nonnumeric", "l: 999999999999999999999999999999x\r\n", sip.FrameInvalidLength},
		{"duplicate after oversized declaration", "l: 999999999999999999999999999999\r\nContent-Length: 2\r\n", sip.FrameInvalidLength},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const body = "ok"
			message := frameTestStart + tt.headers + "\r\n" + body
			input := []byte(message)
			n, err := sip.FrameLength(input, sip.FramingStream, sip.Limits{})
			requireFramingFailure(t, n, err, tt.kind)
			if string(input) != message {
				t.Fatal("framing changed invalid input")
			}
		})
	}
	n, err := sip.FrameLength(nil, sip.FramingMode(255), sip.Limits{})
	requireFramingFailure(t, n, err, sip.FrameInvalidMode)
	for _, limits := range []sip.Limits{{MaxHeaderBytes: -1}, {MaxMessageBytes: -1}} {
		n, err := sip.FrameLength([]byte(frameTestStart+"l: 0\r\n\r\n"), sip.FramingStream, limits)
		requireFramingFailure(t, n, err, sip.FrameInvalidLimits)
	}
}

func TestFrameLengthIntegerBoundary(t *testing.T) {
	const prefix = frameTestStart + "l: "
	const separator = "\r\n\r\n"
	headerBytes := len(prefix) + len(strconv.Itoa(math.MaxInt)) + len(separator)
	maxBody := math.MaxInt - headerBytes
	limits := sip.Limits{MaxMessageBytes: math.MaxInt}
	for _, tt := range []struct {
		length int
		kind   sip.FrameErrorKind
	}{
		{maxBody, sip.FrameIncomplete},
		{maxBody + 1, sip.FrameTooLarge},
	} {
		header := prefix + strconv.Itoa(tt.length) + separator
		if len(header) != headerBytes {
			t.Fatalf("unexpected test fixture header length %d, want %d", len(header), headerBytes)
		}
		n, err := sip.FrameLength([]byte(header), sip.FramingStream, limits)
		requireFramingFailure(t, n, err, tt.kind)
	}
}

func TestFrameLengthBudgetsIncludeSeparatorAndSelectedBody(t *testing.T) {
	const header = frameTestStart + "l: 2\r\n\r\n"
	const frame = header + "ok"
	for _, tt := range []struct {
		name   string
		input  string
		limits sip.Limits
		kind   sip.FrameErrorKind
	}{
		{"separator included", frame, sip.Limits{MaxHeaderBytes: len(header) - 1}, sip.FrameTooLarge},
		{"declared extent checked before reading body", header, sip.Limits{MaxMessageBytes: len(frame) - 1}, sip.FrameTooLarge},
		{"incomplete at sufficient limit", header + "o", sip.Limits{MaxHeaderBytes: len(header), MaxMessageBytes: len(frame)}, sip.FrameIncomplete},
		{"unterminated header at budget", header[:len(header)-2], sip.Limits{MaxHeaderBytes: len(header) - 2}, sip.FrameTooLarge},
		{"default header budget", frameTestStart + "X-Long: " + strings.Repeat("x", 64<<10), sip.Limits{}, sip.FrameTooLarge},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n, err := sip.FrameLength([]byte(tt.input), sip.FramingStream, tt.limits)
			requireFramingFailure(t, n, err, tt.kind)
		})
	}
	input := []byte(frame + "suffix beyond selected message budget")
	limits := sip.Limits{MaxHeaderBytes: len(header), MaxMessageBytes: len(frame)}
	n, err := sip.FrameLength(input, sip.FramingStream, limits)
	if err != nil || n != len(frame) {
		t.Fatalf("full budget and coalesced suffix: got %d, %v; want selected extent %d", n, err, len(frame))
	}
}

func TestDatagramRawExtentAndSelectedSIPMessage(t *testing.T) {
	const media = "Content-Type: application/octet-stream\r\n"
	for _, tt := range []struct {
		name, headers, payload, selected string
		kind                             sip.FrameErrorKind
		rejected                         bool
	}{
		{name: "undeclared binary", headers: media, payload: "A\x00B", selected: "A\x00B"},
		{name: "surplus", headers: media + "l: 3\r\n", payload: "A\x00BZZ", selected: "A\x00B"},
		{name: "zero ignores surplus", headers: media + "l: 0\r\n", payload: "surplus"},
		{name: "exact", headers: media + "Content-Length: 3\r\n", payload: "A\x00B", selected: "A\x00B"},
		{name: "deficit", headers: media + "l: 3\r\n", payload: "A\x00", kind: sip.FrameTruncated, rejected: true},
		{name: "invalid length", headers: media + "l: two\r\n", payload: "A\x00B", kind: sip.FrameInvalidLength, rejected: true},
		{name: "duplicate length", headers: media + "Content-Length: 3\r\nl: 3\r\n", payload: "A\x00B", kind: sip.FrameInvalidLength, rejected: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			header := frameTestStart + tt.headers + "\r\n"
			packet := header + tt.payload
			storage := []byte("!" + packet + "?")
			src := storage[1 : len(storage)-1]
			n, err := sip.FrameLength(src, sip.FramingDatagram, sip.Limits{MaxHeaderBytes: 1, MaxMessageBytes: 1})
			if err != nil || n != len(packet) {
				t.Fatalf("raw extent = %d, %v; want %d", n, err, len(packet))
			}
			n, err = sip.DatagramMessageLength(src, sip.Limits{})
			if tt.rejected {
				requireFramingFailure(t, n, err, tt.kind)
			} else {
				if err != nil || n != len(header)+len(tt.selected) {
					t.Fatalf("selected extent = %d, %v; want %d", n, err, len(header)+len(tt.selected))
				}
				m, err := sip.Parse(src[:n:n])
				if err != nil {
					t.Fatal(err)
				}
				if got := m.Body(); tt.selected == "" {
					if got != nil {
						t.Fatalf("empty selected body = %q", got.Bytes())
					}
				} else if got == nil || string(got.Bytes()) != tt.selected {
					t.Fatalf("unexpected selected body, want %q", tt.selected)
				}
			}
			if string(storage) != "!"+packet+"?" {
				t.Fatal("datagram framing changed caller storage")
			}
		})
	}
	for _, partial := range []string{"", "uninterpreted packet", frameTestStart + "l: 0\r\n"} {
		input := []byte(partial)
		raw, err := sip.FrameLength(input, sip.FramingDatagram, sip.Limits{})
		if err != nil || raw != len(input) {
			t.Fatalf("raw extent of %q = %d, %v", input, raw, err)
		}
		selected, err := sip.DatagramMessageLength(input, sip.Limits{})
		requireFramingFailure(t, selected, err, sip.FrameTruncated)
	}
}

func TestDatagramSelectedExtentOwnsItsLimits(t *testing.T) {
	const header = frameTestStart + "l: 2\r\n\r\n"
	const body = "ok"
	const carried = "discarded surplus"
	limits := sip.Limits{MaxHeaderBytes: len(header), MaxMessageBytes: len(header) + len(body)}
	input := []byte(header + body + carried)
	n, err := sip.DatagramMessageLength(input, limits)
	if err != nil || n != len(header)+len(body) {
		t.Fatalf("surplus changed selected budget: %d, %v", n, err)
	}
	n, err = sip.DatagramMessageLength(input[:len(header)+1], limits)
	requireFramingFailure(t, n, err, sip.FrameTruncated)
	n, err = sip.DatagramMessageLength(input, sip.Limits{MaxHeaderBytes: len(header) - 1})
	requireFramingFailure(t, n, err, sip.FrameTooLarge)

	const undeclared = frameTestStart + "\r\n"
	n, err = sip.DatagramMessageLength([]byte(undeclared+body+carried), sip.Limits{MaxMessageBytes: len(undeclared) + len(body)})
	requireFramingFailure(t, n, err, sip.FrameTooLarge)
	const unterminated = frameTestStart + "l: 0\r\n"
	n, err = sip.DatagramMessageLength([]byte(unterminated), sip.Limits{MaxHeaderBytes: len(unterminated)})
	requireFramingFailure(t, n, err, sip.FrameTruncated)
}

func TestFramingEncoderPreservesBinaryEntityAndLengthSpelling(t *testing.T) {
	const payload = "A\x00\r\n\x00"
	const start = "SIP/2.0 200 Good\r\n"
	for _, tt := range []struct {
		name, mediaRow, lengthRow string
		explicit                  bool
	}{
		{"generated", "Content-Type: application/octet-stream\r\n", "Content-Length: 5\r\n", false},
		{"explicit compact", "c: application/octet-stream\r\n", "l: 5\r\n", true},
		{"explicit canonical", "Content-Type: application/octet-stream\r\n", "Content-Length: 5\r\n", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, err := sip.NewResponse(200, []byte("Good"))
			if err != nil {
				t.Fatal(err)
			}
			media := sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}
			if tt.explicit {
				media = sip.MediaType{}
				for _, field := range []string{tt.mediaRow, tt.lengthRow} {
					name, value, _ := strings.Cut(strings.TrimSuffix(field, "\r\n"), ": ")
					h, err := sip.NewGenericHeader([]byte(name), []byte(value))
					if err != nil {
						t.Fatal(err)
					}
					if err := m.AppendHeader(h); err != nil {
						t.Fatal(err)
					}
				}
			}
			body, err := sip.NewBody(media, []byte(payload))
			if err != nil {
				t.Fatal(err)
			}
			if err := m.SetBody(body); err != nil {
				t.Fatal(err)
			}
			const guard = 0xb7
			want := start + tt.mediaRow + tt.lengthRow + "\r\n" + payload
			bound, err := m.RequiredCapacity()
			if err != nil || bound < len(want) {
				t.Fatalf("capacity = %d, %v", bound, err)
			}
			dst := bytes.Repeat([]byte{guard}, bound+2)
			written, err := m.WriteToBuffer(dst[1 : len(dst)-1])
			if err != nil || written != len(want) || string(dst[1:written+1]) != want {
				t.Fatalf("encode = %d, %v, buffer %q", written, err, dst)
			}
			if dst[0] != guard || dst[len(dst)-1] != guard {
				t.Fatal("serialization touched outside output storage")
			}
			n, err := sip.FrameLength(dst[1:], sip.FramingStream, sip.Limits{})
			if err != nil || n != written {
				t.Fatalf("framing encoded message = %d, %v; want %d", n, err, written)
			}
			parsed, err := sip.Parse(dst[1 : 1+n : 1+n])
			if err != nil || parsed.Body() == nil || string(parsed.Body().Bytes()) != payload {
				t.Fatalf("binary entity round trip failed: %v", err)
			}
		})
	}
}

func FuzzFrameLength(f *testing.F) {
	f.Add([]byte(frameTestStart + "Content-Length: 2\r\n\r\nA\x00more"))
	f.Add([]byte(frameTestStart + "l:\r\n\t3\r\n\r\nA\x00B"))
	f.Add([]byte(frameTestStart + "Content-Length: 2\r\nL: 2\r\n\r\nA\x00"))
	f.Add([]byte(frameTestStart + "X-Note: no length\r\n\r\nA\x00"))
	f.Add([]byte(frameTestStart + "l: 9\r\n\r\nA"))
	f.Fuzz(func(t *testing.T, data []byte) {
		const capacity = 2048
		if len(data) > capacity {
			t.Skip()
		}
		const guard = 0xa9
		storage := bytes.Repeat([]byte{guard}, len(data)+2)
		copy(storage[1:], data)
		end := len(storage) - 1
		src := storage[1:end:end]
		limits := sip.Limits{MaxHeaderBytes: capacity / 2, MaxMessageBytes: capacity}

		n, err := sip.FrameLength(src, sip.FramingStream, limits)
		if err == nil {
			if n <= 0 || n > len(src) {
				t.Fatalf("stream extent %d exceeds counted input %d", n, len(src))
			}
			if exact, err := sip.FrameLength(src[:n:n], sip.FramingStream, limits); err != nil || exact != n {
				t.Fatalf("stream extent unstable without suffix: %d, %v; originally %d", exact, err, n)
			}
			if short, err := sip.FrameLength(src[:n-1:n-1], sip.FramingStream, limits); err == nil || short != 0 {
				t.Fatalf("partial selected frame accepted: %d, %v", short, err)
			}
		} else if n != 0 {
			t.Fatalf("stream returned count %d with error %v", n, err)
		}

		raw, err := sip.FrameLength(src, sip.FramingDatagram, limits)
		if err != nil || raw != len(src) {
			t.Fatalf("raw packet extent = %d, %v for %d octets", raw, err, len(src))
		}
		selected, err := sip.DatagramMessageLength(src, limits)
		if err == nil {
			if selected <= 0 || selected > len(src) {
				t.Fatalf("datagram extent %d exceeds counted input %d", selected, len(src))
			}
			if exact, err := sip.DatagramMessageLength(src[:selected:selected], limits); err != nil || exact != selected {
				t.Fatalf("datagram extent unstable without surplus: %d, %v; originally %d", exact, err, selected)
			}
		} else if selected != 0 {
			t.Fatalf("datagram returned count %d with error %v", selected, err)
		}

		if storage[0] != guard || storage[end] != guard || !bytes.Equal(src, data) {
			t.Fatal("framing modified input or guards")
		}
	})
}

func TestFrameLengthAndWarmedParserAllocateNothing(t *testing.T) {
	src := []byte(benchmarkOptionsEnvelope)
	var parser sip.Parser
	var scratch sip.Scratch
	if _, err := parser.Parse(src, &scratch); err != nil {
		t.Fatal(err)
	}
	for _, withParse := range []bool{false, true} {
		allocations := testing.AllocsPerRun(100, func() {
			n, err := sip.FrameLength(src, sip.FramingStream, sip.Limits{})
			if n != len(src) || err != nil {
				t.Fatalf("frame = %d, %v", n, err)
			}
			if withParse {
				message, err := parser.Parse(src[:n:n], &scratch)
				if err != nil || !message.IsRequest() {
					t.Fatalf("parse selected frame: %v", err)
				}
			}
		})
		if allocations != 0 {
			t.Errorf("frame with warmed parser %t allocated %.2f times per run", withParse, allocations)
		}
	}
}

func BenchmarkFrameLength(b *testing.B) {
	src := []byte(benchmarkOptionsEnvelope)
	b.Run("stream", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		b.ReportAllocs()
		for b.Loop() {
			if n, err := sip.FrameLength(src, sip.FramingStream, sip.Limits{}); err != nil || n != len(src) {
				b.Fatalf("frame = %d, %v", n, err)
			}
		}
	})
	b.Run("stream-and-warmed-parser", func(b *testing.B) {
		var parser sip.Parser
		var scratch sip.Scratch
		if _, err := parser.Parse(src, &scratch); err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(len(src)))
		b.ReportAllocs()
		for b.Loop() {
			n, err := sip.FrameLength(src, sip.FramingStream, sip.Limits{})
			if err != nil || n != len(src) {
				b.Fatalf("frame = %d, %v", n, err)
			}
			if m, err := parser.Parse(src[:n:n], &scratch); err != nil || !m.IsRequest() {
				b.Fatalf("parse = %v, %v", m, err)
			}
		}
	})
	for _, tt := range []struct {
		name string
		src  []byte
		kind sip.FrameErrorKind
	}{
		{"fragmented-prefix", src[: len(src)-1 : len(src)-1], sip.FrameIncomplete},
		{"malformed-length", []byte(frameTestStart + "l: 5x\r\n\r\n"), sip.FrameInvalidLength},
	} {
		b.Run(tt.name, func(b *testing.B) {
			n, err := sip.FrameLength(tt.src, sip.FramingStream, sip.Limits{})
			var frameErr *sip.FrameError
			if n != 0 || !errors.As(err, &frameErr) || frameErr.Kind != tt.kind {
				b.Fatalf("frame = %d, %v; want error kind %v", n, err, tt.kind)
			}
			b.SetBytes(int64(len(tt.src)))
			b.ReportAllocs()
			for b.Loop() {
				if n, err := sip.FrameLength(tt.src, sip.FramingStream, sip.Limits{}); err == nil || n != 0 {
					b.Fatalf("frame = %d, %v; want a framing failure", n, err)
				}
			}
		})
	}
}
