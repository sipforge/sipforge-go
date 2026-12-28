package transport

import (
	"bytes"
	"io"

	"github.com/sipforge/sipforge-go/internal/framing"
	"github.com/sipforge/sipforge-go/sip"
)

// FrameScanner finds SIP message boundaries in a byte stream. It keeps only
// offsets. The caller owns the buffer and must serialize access to the scanner.
// The zero value uses the default SIP framing limits.
type FrameScanner struct {
	headerLimit  int
	messageLimit int
	scanned      int
	extent       int
}

// NewFrameScanner creates a scanner with the supplied header and message
// limits. Zero limits select the defaults. Negative limits return a
// [sip.FrameError] with kind [sip.FrameInvalidLimits].
func NewFrameScanner(limits sip.Limits) (FrameScanner, error) {
	headerLimit, messageLimit, ok := framing.Limits(limits.MaxHeaderBytes, limits.MaxMessageBytes)
	if !ok {
		return FrameScanner{}, &sip.FrameError{Kind: sip.FrameInvalidLimits}
	}
	return FrameScanner{headerLimit: headerLimit, messageLimit: messageLimit}, nil
}

// MaxMessageBytes returns the scanner's effective limit for one frame.
func (s *FrameScanner) MaxMessageBytes() int {
	if s.messageLimit != 0 {
		return s.messageLimit
	}
	_, messageLimit, _ := framing.Limits(0, 0)
	return messageLimit
}

// Scan returns the number of leading CRLF bytes to discard and the counted
// length of the following frame. The length is zero until the headers are
// complete. A positive length can exceed the remaining bytes while the body
// is still arriving. Pass the same pending frame prefix on the next call
// after discarding the returned leading bytes and appending any new bytes.
// Call Reset after consuming the frame or discarding the buffered data.
func (s *FrameScanner) Scan(pending []byte) (skipped, extent int, err error) {
	if s.extent != 0 {
		return 0, s.extent, nil
	}
	for bytes.HasPrefix(pending[skipped:], []byte("\r\n")) {
		skipped += 2
	}
	if skipped != 0 {
		s.Reset()
		pending = pending[skipped:]
	}
	if s.headerLimit == 0 {
		s.headerLimit, s.messageLimit, _ = framing.Limits(0, 0)
	}
	headers := pending[:min(len(pending), s.headerLimit)]
	// Callers should reset before discarding bytes, but a shorter slice
	// must still be safe to scan.
	if s.scanned > len(headers) {
		s.scanned = 0
	}
	end := bytes.Index(headers[s.scanned:], []byte(framing.Separator))
	if end < 0 {
		if len(headers) == s.headerLimit {
			return skipped, 0, &sip.FrameError{Kind: sip.FrameTooLarge}
		}
		// Retain the overlap that can form a separator with the next read.
		s.scanned = max(0, len(headers)-len(framing.Separator)+1)
		return skipped, 0, nil
	}
	end += s.scanned
	bodyStart := end + len(framing.Separator)
	length, present, failure := framing.ContentLength(headers[:end+2], s.messageLimit-bodyStart)
	if failure != 0 {
		return skipped, 0, &sip.FrameError{Kind: sip.FrameErrorKind(failure)}
	}
	if !present {
		return skipped, 0, &sip.FrameError{Kind: sip.FrameMissingLength}
	}
	s.extent = bodyStart + length
	return skipped, s.extent, nil
}

// Reset clears the remembered frame boundary and preserves the limits.
func (s *FrameScanner) Reset() {
	s.scanned = 0
	s.extent = 0
}

// IncompleteFrameError reports that a stream reached EOF with a partial SIP
// frame. It matches [io.ErrUnexpectedEOF] and exposes [sip.FrameTruncated].
type IncompleteFrameError struct{}

func (IncompleteFrameError) Error() string { return "truncated SIP stream frame" }

func (IncompleteFrameError) Unwrap() []error {
	return []error{io.ErrUnexpectedEOF, &sip.FrameError{Kind: sip.FrameTruncated}}
}
