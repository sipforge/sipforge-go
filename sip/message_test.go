package sip_test

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestMessageApprovedParseCloneAndCountedWrite(t *testing.T) {
	const wire = "OPTIONS sip:agent@example.net SIP/2.0\r\n" +
		"X-Note: first\r\nc: application/octet-stream;profile=sample\r\nl: 4\r\n\r\nA\x00B\x00"
	src := []byte("!" + wire + "?")
	end := 1 + len(wire)
	var parser sip.Parser
	var scratch sip.Scratch
	for _, parse := range []func([]byte) (*sip.Message, error){
		sip.Parse,
		func(src []byte) (*sip.Message, error) { return parser.Parse(src, &scratch) },
	} {
		message, err := parse(src[1:end:end])
		if err != nil || message == nil || !message.IsRequest() || message.StatusCode() != 0 {
			t.Fatalf("parse returned message %v, error %v", message, err)
		}
		requireMessageWire(t, message, wire)
		clone, err := message.Clone()
		if err != nil || clone == message {
			t.Fatalf("clone returned original %t, error %v", clone == message, err)
		}
		if string(src) != "!"+wire+"?" {
			t.Fatal("source changed")
		}
		clear(src[1:end])
		response, err := parser.Parse([]byte("SIP/2.0 204 Empty\r\n\r\n"), &scratch)
		if err != nil || response == nil || response.IsRequest() || response.StatusCode() != 204 {
			t.Fatalf("response parsed as %v, error %v", response, err)
		}
		requireMessageWire(t, clone, wire)
		copy(src[1:end], wire)
	}
}

func requireMessageWire(t *testing.T, message *sip.Message, expected string) {
	t.Helper()
	required, err := message.RequiredCapacity()
	if err != nil || required < len(expected) {
		t.Fatalf("RequiredCapacity = %d, %v", required, err)
	}
	const guard = byte(0xB7)
	dst := bytes.Repeat([]byte{guard}, required+2)
	if n, err := message.WriteToBuffer(dst[1 : len(dst)-1]); err != nil || n != len(expected) || string(dst[1:1+n]) != expected {
		t.Fatalf("write = %d, %v, destination = %q", n, err, dst)
	}
	if dst[0] != guard || dst[len(dst)-1] != guard {
		t.Fatal("write touched destination guards")
	}
	if n, err := message.WriteToBuffer(dst[1:2]); n != 0 || !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("short write = %d, %v", n, err)
	}
}

const benchmarkOptionsEnvelope = "OPTIONS sip:agent@example.net SIP/2.0\r\n" +
	"Via: SIP/2.0/UDP client.example.net;branch=z9hG4bK-options\r\n" +
	"From: <sip:client@example.net>;tag=client\r\n" +
	"To: <sip:agent@example.net>\r\nCall-ID: options@client.example.net\r\n" +
	"CSeq: 1 OPTIONS\r\nMax-Forwards: 70\r\nContent-Length: 0\r\n\r\n"

func FuzzMessageEnvelopeCounted(f *testing.F) {
	f.Add([]byte(benchmarkOptionsEnvelope))
	f.Add([]byte("SIP/2.0 200 Good\r\nX-Test: first\r\n\tsecond\r\nc: text/plain\r\nl: 3\r\n\r\nA\x00\x00"))
	f.Add([]byte("X-Example https://example.net/a%2Fb SIP/2.0\r\n\r\n"))
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 2048 {
			t.Skip()
		}
		const guard = byte(0xB7)
		input := bytes.Repeat([]byte{guard}, len(src)+2)
		copy(input[1:], src)
		end := 1 + len(src)
		message, err := sip.Parse(input[1:end:end])
		if !bytes.Equal(input[1:end], src) || input[0] != guard || input[end] != guard {
			t.Fatal("parse modified input storage")
		}
		if err != nil {
			if message != nil {
				t.Fatal("failed parse returned a message")
			}
			return
		}
		capacity, err := message.RequiredCapacity()
		if err != nil {
			return
		}
		if capacity > 8192 {
			t.Fatalf("unexpected capacity %d for %d parsed bytes", capacity, len(src))
		}
		output := bytes.Repeat([]byte{guard}, capacity+2)
		n, err := message.WriteToBuffer(output[1 : capacity+1 : capacity+1])
		if err != nil || n <= 0 || n > capacity {
			t.Fatalf("write into required capacity = %d, %v", n, err)
		}
		if output[0] != guard || output[capacity+1] != guard || !bytes.Equal(input[1:end], src) {
			t.Fatal("write modified source or destination guards")
		}
		roundTrip, err := sip.Parse(output[1 : 1+n : 1+n])
		if err != nil || roundTrip.IsRequest() != message.IsRequest() || roundTrip.StatusCode() != message.StatusCode() {
			t.Fatalf("encoded prefix failed round trip: %v", err)
		}
	})
}

func BenchmarkMessageEnvelope(b *testing.B) {
	src := []byte(benchmarkOptionsEnvelope)
	b.Run("warmed-scratch", func(b *testing.B) {
		var parser sip.Parser
		var scratch sip.Scratch
		if _, err := parser.Parse(src, &scratch); err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(len(src)))
		b.ReportAllocs()
		for b.Loop() {
			if message, err := parser.Parse(src, &scratch); err != nil || !message.IsRequest() {
				b.Fatalf("parse failed: %v", err)
			}
		}
	})
	b.Run("growing-scratch", func(b *testing.B) {
		var parser sip.Parser
		b.SetBytes(int64(len(src)))
		b.ReportAllocs()
		for b.Loop() {
			var scratch sip.Scratch
			if message, err := parser.Parse(src, &scratch); err != nil || !message.IsRequest() {
				b.Fatalf("parse failed: %v", err)
			}
		}
	})
	b.Run("convenience", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		b.ReportAllocs()
		for b.Loop() {
			if message, err := sip.Parse(src); err != nil || !message.IsRequest() {
				b.Fatalf("parse failed: %v", err)
			}
		}
	})
	b.Run("malformed-start", func(b *testing.B) {
		src := []byte("OPTIONS sip:agent@example.net SIP/3.0\r\n\r\n")
		var parser sip.Parser
		var scratch sip.Scratch
		b.SetBytes(int64(len(src)))
		b.ReportAllocs()
		for b.Loop() {
			if message, err := parser.Parse(src, &scratch); err == nil || message != nil {
				b.Fatalf("malformed start parsed: %v", err)
			}
		}
	})
	b.Run("recoverable-diagnostic", func(b *testing.B) {
		src := []byte("OPTIONS sip:agent@example.net SIP/2.0\r\nInvalid row\r\n\r\n")
		var scratch sip.Scratch
		var reports int
		parser := sip.NewParser(sip.ParserOptions{Diagnostic: func(*sip.ParseError) { reports++ }})
		b.SetBytes(int64(len(src)))
		b.ReportAllocs()
		for b.Loop() {
			if message, err := parser.Parse(src, &scratch); err != nil || !message.IsRequest() {
				b.Fatalf("parse failed: %v", err)
			}
		}
		if reports != b.N {
			b.Fatalf("diagnostic count = %d, want %d", reports, b.N)
		}
	})
	b.Run("write", func(b *testing.B) {
		message, err := sip.Parse(src)
		if err != nil {
			b.Fatal(err)
		}
		capacity, err := message.RequiredCapacity()
		if err != nil {
			b.Fatal(err)
		}
		dst := make([]byte, capacity)
		b.SetBytes(int64(len(src)))
		b.ReportAllocs()
		for b.Loop() {
			if written, err := message.WriteToBuffer(dst); err != nil || written != len(src) {
				b.Fatalf("write = %d, %v", written, err)
			}
		}
	})
}
