package transport_test

import (
	"errors"
	"io"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

func TestFrameScannerFindsIncrementalExtent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers string
		body    string
		failure sip.FrameErrorKind
	}{
		{"folded compact length", "L:\r\n 4\r\n", "a\x00b\x00", 0},
		{"duplicate compact length", "Content-Length: 0\r\nl: 0\r\n", "", sip.FrameInvalidLength},
		{"missing length", "X-Test: 0\r\n", "", sip.FrameMissingLength},
		{"invalid length", "l: +1\r\n", "", sip.FrameInvalidLength},
		{"overflowing length", "l: 9999999999999999999999999\r\n", "", sip.FrameTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const leading = "\r\n\r\n"
			headers := "OPTIONS sip:a@example.test SIP/2.0\r\n" + tc.headers + "\r\n"
			wire := leading + headers + tc.body
			scanner, err := transport.NewFrameScanner(sip.Limits{MaxHeaderBytes: 256, MaxMessageBytes: 512})
			if err != nil {
				t.Fatal(err)
			}
			var pending []byte
			var discarded int
			for i := 0; i < len(wire); i++ {
				pending = append(pending, wire[i])
				skipped, extent, err := scanner.Scan(pending)
				pending = pending[skipped:]
				discarded += skipped
				if i+1 < len(leading)+len(headers) {
					if extent != 0 || err != nil {
						t.Fatalf("extent before complete headers = %d, %v", extent, err)
					}
					continue
				}
				if tc.failure != 0 {
					var failure *sip.FrameError
					if extent != 0 || !errors.As(err, &failure) || failure.Kind != tc.failure {
						t.Fatalf("framing failure = %d, %v; want kind %v", extent, err, tc.failure)
					}
					return
				}
				if extent != len(headers)+len(tc.body) || err != nil || discarded != len(leading) {
					t.Fatalf("framing outcome = %d, %v at start %d", extent, err, discarded)
				}
			}
		})
	}
	var truncated *sip.FrameError
	err := transport.IncompleteFrameError{}
	if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.As(err, &truncated) || truncated.Kind != sip.FrameTruncated {
		t.Fatalf("stream truncation = %v", err)
	}
}

func TestFrameScannerResetWithCoalescedInput(t *testing.T) {
	const (
		first  = "OPTIONS sip:first.example.test SIP/2.0\r\nContent-Length: 4\r\n\r\n"
		body   = "a\x00b\x00"
		second = "OPTIONS sip:second.example.test SIP/2.0\r\nContent-Length: 0\r\n\r\n"
	)
	scanner, err := transport.NewFrameScanner(sip.Limits{MaxHeaderBytes: 256, MaxMessageBytes: 512})
	if err != nil {
		t.Fatal(err)
	}
	if got := scanner.MaxMessageBytes(); got != 512 {
		t.Fatalf("message limit = %d, want 512", got)
	}
	if skip, extent, err := scanner.Scan([]byte(first)); skip != 0 || extent != len(first)+len(body) || err != nil {
		t.Fatalf("boundary with pending body = (%d, %d, %v)", skip, extent, err)
	}
	pending := []byte(first + body + "\r\n" + second)
	skip, extent, err := scanner.Scan(pending)
	if skip != 0 || extent != len(first)+len(body) || err != nil {
		t.Fatalf("coalesced first boundary = (%d, %d, %v)", skip, extent, err)
	}
	scanner.Reset()
	if skip, extent, err := scanner.Scan(pending[extent:]); skip != 2 || extent != len(second) || err != nil {
		t.Fatalf("second boundary = (%d, %d, %v), want (2, %d, nil)", skip, extent, err, len(second))
	}
}

func TestFrameScannerLimits(t *testing.T) {
	var invalid *sip.FrameError
	if _, err := transport.NewFrameScanner(sip.Limits{MaxMessageBytes: -1}); !errors.As(err, &invalid) || invalid.Kind != sip.FrameInvalidLimits {
		t.Fatalf("negative limit error = %v, want invalid limits", err)
	}
	var scanner transport.FrameScanner
	const empty = "OPTIONS sip:a.example.test SIP/2.0\r\nContent-Length: 0\r\n\r\n"
	if _, extent, err := scanner.Scan([]byte(empty)); extent != len(empty) || err != nil {
		t.Fatalf("zero scanner boundary = (%d, %v), want (%d, nil)", extent, err, len(empty))
	}
}
