package text

import (
	"bytes"
	"fmt"
)

// SkipMode selects the whitespace automatically skipped by a Scanner.
type SkipMode uint8

const (
	// SkipNone leaves all whitespace available.
	SkipNone SkipMode = iota
	// SkipHorizontal skips ASCII spaces and tabs.
	SkipHorizontal
	// SkipContinuation skips spaces and tabs and any CRLF followed by indentation.
	SkipContinuation
	// SkipNewline skips spaces and tabs and any CRLF.
	SkipNewline
)

// Position identifies a cursor with a zero-based byte offset, a one-based
// line and a zero-based byte column.
type Position struct {
	Offset int
	Line   int
	Column int
}

// ScanError describes a scanning failure at Position.
type ScanError struct {
	Position Position
	op       string
	detail   string
}

// Error returns a description of the failure and its location.
func (e *ScanError) Error() string {
	p := e.Position
	return fmt.Sprintf("%s at byte %d (line %d, column %d): %s", e.op, p.Offset, p.Line, p.Column, e.detail)
}

// QuotePair defines the opening and closing bytes of an ordinary quoted span.
type QuotePair struct {
	Open  byte
	Close byte
}

// Scanner traverses a counted byte slice. The zero value scans an empty span.
// The scanner and its returned views borrow immutable input. Callers must
// keep the input unchanged while using the scanner or any view. Use a scanner
// from one goroutine at a time.
type Scanner struct {
	src    []byte
	offset int
	line   int // zero-based internally
	column int
	mode   SkipMode
}

// NewScanner starts scanning src and applies the configured whitespace mode.
func NewScanner(src []byte, mode SkipMode) Scanner {
	s := Scanner{src: src, mode: mode}
	s.skipConfigured()
	return s
}

// EOF reports whether the cursor is at the end of the input.
func (s Scanner) EOF() bool {
	return s.offset == len(s.src)
}

// Position returns the current byte, line and column coordinates.
func (s Scanner) Position() Position {
	return Position{Offset: s.offset, Line: s.line + 1, Column: s.column}
}

// PeekMembers returns the prefix of set members and the byte following it.
// The following byte is zero at the end of the input. The cursor stays in place.
// Calling PeekMembers at EOF returns a positioned error.
func (s Scanner) PeekMembers(set ByteSet) ([]byte, byte, error) {
	return s.peekPrefix(set, true, "peek members")
}

// PeekUntil returns the prefix preceding a set member and the byte following
// it. The following byte is zero at the end of the input. The cursor stays in
// place. Calling PeekUntil at EOF returns a positioned error.
func (s Scanner) PeekUntil(set ByteSet) ([]byte, byte, error) {
	return s.peekPrefix(set, false, "peek until delimiter")
}

func (s *Scanner) peekPrefix(set ByteSet, members bool, op string) ([]byte, byte, error) {
	if s.EOF() {
		return nil, 0, s.fail(op, "end of input")
	}
	end := s.offset + prefixLen(s.src[s.offset:], set, members)
	var following byte
	if end < len(s.src) {
		following = s.src[end]
	}
	return s.src[s.offset:end:end], following, nil
}

// ReadMembers consumes the longest run of set members and applies configured
// skipping. It returns a positioned error if the first byte is absent or not
// a set member.
func (s *Scanner) ReadMembers(set ByteSet) ([]byte, error) {
	n := prefixLen(s.src[s.offset:], set, true)
	if n == 0 {
		return nil, s.fail("read members", "expected a set member")
	}
	return s.readSpan(n), nil
}

// ReadByte consumes one byte and applies configured skipping. At EOF it
// returns a positioned error.
func (s *Scanner) ReadByte() (byte, error) {
	if s.EOF() {
		return 0, s.fail("read byte", "end of input")
	}
	b := s.src[s.offset]
	s.advance(1)
	s.skipConfigured()
	return b, nil
}

// Read consumes exactly n bytes before applying configured skipping. A zero
// count leaves the cursor unchanged, as do negative or out-of-range counts,
// which return positioned errors.
func (s *Scanner) Read(n int) ([]byte, error) {
	if n < 0 || n > len(s.src)-s.offset {
		return nil, s.fail("read span", "count outside remaining input")
	}
	if n == 0 {
		return s.src[s.offset:s.offset:s.offset], nil
	}
	return s.readSpan(n), nil
}

// Advance moves across n bytes and applies configured skipping if skip is
// true. A zero count leaves the cursor unchanged, as do negative or
// out-of-range counts, which return positioned errors.
func (s *Scanner) Advance(n int, skip bool) error {
	if n < 0 || n > len(s.src)-s.offset {
		return s.fail("advance", "count outside remaining input")
	}
	if n == 0 {
		return nil
	}
	s.advance(n)
	if skip {
		s.skipConfigured()
	}
	return nil
}

// ReadUntil consumes the range preceding the first byte in set, or consumes
// the remainder if no delimiter is present. It then applies configured skipping.
func (s *Scanner) ReadUntil(set ByteSet) []byte {
	return s.readSpan(prefixLen(s.src[s.offset:], set, false))
}

// ReadUntilByte consumes the range preceding delimiter, or consumes the
// remainder if delimiter is absent. It then applies configured skipping.
func (s *Scanner) ReadUntilByte(delimiter byte) []byte {
	src := s.src[s.offset:]
	n := bytes.IndexByte(src, delimiter)
	if n < 0 {
		n = len(src)
	}
	return s.readSpan(n)
}

// ReadUntilAny consumes the range preceding any literal byte in delimiters,
// or consumes the remainder if none is present. It then applies configured skipping.
func (s *Scanner) ReadUntilAny(delimiters string) []byte {
	if len(delimiters) == 1 {
		return s.ReadUntilByte(delimiters[0])
	}
	return s.ReadUntil(NewByteSet(delimiters))
}

// ReadQuoted consumes a span enclosed by one of the supplied quote pairs and
// applies configured skipping. If multiple pairs use the same opening byte,
// the first pair wins. A failure leaves the cursor in place and an
// unterminated span reports the position at the end of the input.
func (s *Scanner) ReadQuoted(pairs ...QuotePair) ([]byte, error) {
	if s.EOF() {
		return nil, s.fail("read quoted span", "end of input")
	}
	src := s.src[s.offset:]
	for _, pair := range pairs {
		if src[0] != pair.Open {
			continue
		}
		if i := bytes.IndexByte(src[1:], pair.Close); i >= 0 {
			return s.readSpan(i + 2), nil
		}
		end := *s
		end.advance(len(src))
		return nil, end.fail("read quoted span", "missing closing quote")
	}
	return nil, s.fail("read quoted span", "expected an opening quote")
}

// SkipHorizontalSpace consumes spaces and tabs at the current cursor,
// regardless of the configured mode.
func (s *Scanner) SkipHorizontalSpace() {
	s.advance(horizontalLen(s.src[s.offset:]))
}

// ReadNewline consumes one CRLF, CR or LF without applying configured
// skipping. Any other input gives a positioned error and keeps the cursor.
func (s *Scanner) ReadNewline() error {
	n := newlineLen(s.src[s.offset:])
	if n == 0 {
		return s.fail("read newline", "expected a line break")
	}
	s.advance(n)
	return nil
}

// SkipLine consumes the rest of the line, including its line break when
// present, without applying configured skipping.
func (s *Scanner) SkipLine() {
	src := s.src[s.offset:]
	n := bytes.IndexAny(src, "\r\n")
	if n < 0 {
		s.advance(len(src))
		return
	}
	s.advance(n + newlineLen(src[n:]))
}

func (s *Scanner) fail(op, detail string) *ScanError {
	return &ScanError{Position: s.Position(), op: op, detail: detail}
}

func (s *Scanner) readSpan(n int) []byte {
	start := s.offset
	end := start + n
	s.advance(n)
	s.skipConfigured()
	return s.src[start:end:end]
}

func (s *Scanner) advance(n int) {
	end := s.offset + n
	for i := s.offset; i < end; i++ {
		switch s.src[i] {
		case '\r':
			s.line++
			s.column = 0
		case '\n':
			// A fixed-size read may already have consumed the CR in CRLF.
			if i == 0 || s.src[i-1] != '\r' {
				s.line++
			}
			s.column = 0
		default:
			s.column++
		}
	}
	s.offset = end
}

func (s *Scanner) skipConfigured() {
	if s.mode < SkipHorizontal || s.mode > SkipNewline {
		return
	}
	src := s.src[s.offset:]
	n := horizontalLen(src)
	for s.mode != SkipHorizontal && len(src)-n >= 2 && src[n] == '\r' && src[n+1] == '\n' {
		if s.mode == SkipContinuation && (len(src)-n == 2 || !isHorizontal(src[n+2])) {
			break
		}
		n += 2
		n += horizontalLen(src[n:])
	}
	s.advance(n)
}

func prefixLen(src []byte, set ByteSet, members bool) int {
	for i, b := range src {
		if set.Has(b) != members {
			return i
		}
	}
	return len(src)
}

func horizontalLen(src []byte) int {
	for i, b := range src {
		if !isHorizontal(b) {
			return i
		}
	}
	return len(src)
}

func isHorizontal(b byte) bool {
	return b == ' ' || b == '\t'
}

func newlineLen(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	switch src[0] {
	case '\r':
		if len(src) > 1 && src[1] == '\n' {
			return 2
		}
		return 1
	case '\n':
		return 1
	default:
		return 0
	}
}
