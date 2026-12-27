package text

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestScannerCountedInput(t *testing.T) {
	empty := NewScanner(nil, SkipNone)
	if !empty.EOF() {
		t.Fatal("empty scanner is not at EOF")
	}
	assertScannerPosition(t, &empty, Position{Line: 1})

	const sample = "a\x00b\x00"
	for _, tc := range []struct {
		name, neighbor string
		limitCapacity  bool
	}{
		{"exact allocation", "", true},
		{"nonzero guard", "\xFF", false},
		{"adjacent frame", "NEXT\r\n", true},
		{"adjacent frame with spare capacity", "NEXT\r\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backing := []byte(sample + tc.neighbor)
			src := backing[:len(sample)]
			if tc.limitCapacity {
				src = backing[:len(sample):len(sample)]
			}
			s := NewScanner(src, SkipNone)
			span, err := s.Read(len(sample))
			if err != nil {
				t.Fatal(err)
			}
			assertScannerSpan(t, span, src, 0, sample)
			assertScannerPosition(t, &s, Position{Offset: 4, Line: 1, Column: 4})
			if !s.EOF() || string(backing) != sample+tc.neighbor {
				t.Fatalf("EOF = %t, input backing = %q", s.EOF(), backing)
			}

			src[2] = 'X'
			if string(span) != "a\x00X\x00" {
				t.Fatalf("borrow after source mutation = %q", span)
			}
		})
	}
}

func TestScannerByteSetOperations(t *testing.T) {
	var original ByteSet
	original.AddRange('a', 'd')
	duplicate := original
	duplicate.Remove('b')
	if !original.Has('b') || duplicate.Has('b') || !duplicate.Has('c') || !original.Has('c') || duplicate.Has('d') || original.Has('d') {
		t.Fatal("half-open range or independent membership edit failed")
	}

	edited := NewByteSet("\x00a\x80\xFF\x80")
	edited.AddRange(-10, 2)
	edited.AddRange(254, 270)
	edited.RemoveRange(-5, 1)
	edited.RemoveRange(255, 257)
	edited.AddRange(128, 128)
	edited.AddRange(129, 128)
	edited.RemoveRange(255, 1)
	edited.AddRange(-20, -1)
	edited.AddRange(260, 1000)
	edited.RemoveRange(-20, -1)
	edited.RemoveRange(260, 1000)
	const expectedEdits = "\x01a\x80\xFE"

	letters := ASCIILetters()
	digits := ASCIIDigits()
	union := letters.Union(digits)
	inverted := union.Invert()
	for i := range 256 {
		b := byte(i)
		letter := 'A' <= b && b <= 'Z' || 'a' <= b && b <= 'z'
		digit := '0' <= b && b <= '9'
		wantEdited := strings.IndexByte(expectedEdits, b) >= 0
		if edited.Has(b) != wantEdited || letters.Has(b) != letter || digits.Has(b) != digit ||
			union.Has(b) != (letter || digit) || inverted.Has(b) != (!letter && !digit) {
			t.Errorf("byte %02x: edited=%t want %t, letters=%t want %t, digits=%t want %t, union=%t, complement=%t",
				b, edited.Has(b), wantEdited, letters.Has(b), letter, digits.Has(b), digit, union.Has(b), inverted.Has(b))
		}
	}
}

func TestScannerMembership(t *testing.T) {
	letters := ASCIILetters()
	for _, tc := range []struct {
		name, input, want string
		following         byte
	}{
		{"next byte", "ab1", "ab", '1'},
		{"initial nonmember", "1a", "", '1'},
		{"end of input", "abc", "abc", 0},
		{"literal NUL", "a\x00b", "a", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.input)
			s := NewScanner(src, SkipNone)
			span, following, err := s.PeekMembers(letters)
			if err != nil || following != tc.following {
				t.Fatalf("lookahead following = %02x, error = %v, want %02x and nil", following, err, tc.following)
			}
			assertScannerSpan(t, span, src, 0, tc.want)
			assertScannerPosition(t, &s, Position{Line: 1})
		})
	}

	src := []byte("ab,cd")
	s := NewScanner(src, SkipNone)
	got, err := s.ReadMembers(letters)
	if err != nil {
		t.Fatal(err)
	}
	assertScannerSpan(t, got, src, 0, "ab")
	assertScannerPosition(t, &s, Position{Offset: 2, Line: 1, Column: 2})
	if next, err := s.ReadByte(); err != nil || next != ',' {
		t.Fatalf("read preserved delimiter = (%q, %v)", next, err)
	}
}

func TestScannerDelimiters(t *testing.T) {
	for _, tc := range []struct {
		name, input, delimiters, want string
		following                     byte
	}{
		{"delimiter follows token", "alpha,beta", ",", "alpha", ','},
		{"delimiter at cursor", ",beta", ",", "", ','},
		{"delimiter absent", "beta", ",", "beta", 0},
		{"literal NUL delimiter", "a\x00b", "\x00", "a", 0},
		{"non-ASCII delimiter", "a\xFFb", "\xFF", "a", 0xFF},
		{"first of several delimiter bytes", "a\x80b,c", ",\x80", "a", 0x80},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.input)
			set := NewByteSet(tc.delimiters)
			s := NewScanner(src, SkipNone)
			span, following, err := s.PeekUntil(set)
			if err != nil || following != tc.following {
				t.Fatalf("delimiter lookahead = (%q, %02x, %v), want following byte %02x", span, following, err, tc.following)
			}
			assertScannerSpan(t, span, src, 0, tc.want)
			assertScannerPosition(t, &s, Position{Line: 1})

			reads := []struct {
				name string
				read func(*Scanner) []byte
			}{
				{"set", func(s *Scanner) []byte { return s.ReadUntil(set) }},
				{"byte list", func(s *Scanner) []byte { return s.ReadUntilAny(tc.delimiters) }},
			}
			if len(tc.delimiters) == 1 {
				reads = append(reads, struct {
					name string
					read func(*Scanner) []byte
				}{"byte", func(s *Scanner) []byte { return s.ReadUntilByte(tc.delimiters[0]) }})
			}
			for _, read := range reads {
				t.Run(read.name, func(t *testing.T) {
					s := NewScanner(src, SkipNone)
					assertScannerSpan(t, read.read(&s), src, 0, tc.want)
					assertScannerPosition(t, &s, Position{Offset: len(tc.want), Line: 1, Column: len(tc.want)})
					if len(tc.want) == len(src) {
						if !s.EOF() {
							t.Fatal("scanner did not reach EOF")
						}
					} else if b, err := s.ReadByte(); b != tc.following || err != nil {
						t.Fatalf("read preserved delimiter = (%02x, %v), want %02x", b, err, tc.following)
					}
				})
			}
		})
	}
}

func TestScannerFixedReadsAndAdvance(t *testing.T) {
	src := []byte(":a b,")
	s := NewScanner(src, SkipNone)
	if b, err := s.ReadByte(); b != ':' || err != nil {
		t.Fatalf("first byte = (%q, %v)", b, err)
	}
	got, err := s.Read(3)
	if err != nil {
		t.Fatal(err)
	}
	assertScannerSpan(t, got, src, 1, "a b")
	assertScannerPosition(t, &s, Position{Offset: 4, Line: 1, Column: 4})

	for _, tc := range []struct {
		name string
		skip bool
		want Position
	}{
		{"advance without skip", false, Position{Offset: 1, Line: 1, Column: 1}},
		{"advance with skip", true, Position{Offset: 3, Line: 1, Column: 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewScanner([]byte("a \tb"), SkipHorizontal)
			if err := s.Advance(1, tc.skip); err != nil {
				t.Fatal(err)
			}
			assertScannerPosition(t, &s, tc.want)
		})
	}
	s = NewScanner([]byte("a b"), SkipHorizontal)
	if err := s.Advance(1, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Advance(0, true); err != nil {
		t.Fatal(err)
	}
	zero, err := s.Read(0)
	if err != nil || len(zero) != 0 || cap(zero) != 0 {
		t.Fatalf("read zero = (%q, %v), capacity %d", zero, err, cap(zero))
	}
	assertScannerPosition(t, &s, Position{Offset: 1, Line: 1, Column: 1})
}

func TestScannerQuotedRead(t *testing.T) {
	pairs := []QuotePair{{Open: '"', Close: '"'}, {Open: '[', Close: ']'}}
	for _, tc := range []struct {
		name, src, want string
		mode            SkipMode
		offset          int
	}{
		{"double quotes", "\"a b\",", "\"a b\"", SkipNone, 5},
		{"uses close for selected open", "[a\"\x00b] \t,", "[a\"\x00b]", SkipHorizontal, 8},
		{"empty quote", "\"\"", "\"\"", SkipNone, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			s := NewScanner(src, tc.mode)
			span, err := s.ReadQuoted(pairs...)
			if err != nil {
				t.Fatal(err)
			}
			assertScannerSpan(t, span, src, 0, tc.want)
			assertScannerPosition(t, &s, Position{Offset: tc.offset, Line: 1, Column: tc.offset})
		})
	}
}

func TestScannerWhitespaceModes(t *testing.T) {
	const input = " \ta \t\r\n\tb\r\nc"
	for _, tc := range []struct {
		name            string
		mode            SkipMode
		initial, afterA Position
	}{
		{"horizontal", SkipHorizontal, Position{Offset: 2, Line: 1, Column: 2}, Position{Offset: 5, Line: 1, Column: 5}},
		{"continuation", SkipContinuation, Position{Offset: 2, Line: 1, Column: 2}, Position{Offset: 8, Line: 2, Column: 1}},
		{"newline", SkipNewline, Position{Offset: 2, Line: 1, Column: 2}, Position{Offset: 8, Line: 2, Column: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(input)
			s := NewScanner(src, tc.mode)
			assertScannerPosition(t, &s, tc.initial)
			span, err := s.ReadMembers(ASCIILetters())
			if err != nil {
				t.Fatal(err)
			}
			assertScannerSpan(t, span, src, 2, "a")
			assertScannerPosition(t, &s, tc.afterA)

			if tc.mode == SkipHorizontal {
				return
			}
			span, err = s.ReadMembers(ASCIILetters())
			if err != nil {
				t.Fatal(err)
			}
			assertScannerSpan(t, span, src, 8, "b")
			if tc.mode == SkipContinuation {
				assertScannerPosition(t, &s, Position{Offset: 9, Line: 2, Column: 2})
				if err := s.ReadNewline(); err != nil {
					t.Fatal(err)
				}
			}
			assertScannerPosition(t, &s, Position{Offset: 11, Line: 3})
		})
	}

	s := NewScanner([]byte(input), SkipNone)
	assertScannerPosition(t, &s, Position{Line: 1})
	s.SkipHorizontalSpace()
	assertScannerPosition(t, &s, Position{Offset: 2, Line: 1, Column: 2})
	if b, err := s.ReadByte(); b != 'a' || err != nil {
		t.Fatalf("byte after explicit horizontal skip = (%q, %v)", b, err)
	}
	assertScannerPosition(t, &s, Position{Offset: 3, Line: 1, Column: 3})

	for _, mode := range []SkipMode{SkipHorizontal, SkipContinuation, SkipNewline} {
		for _, terminal := range []string{"\r", "\n"} {
			s := NewScanner([]byte(" \t"+terminal+"after"), mode)
			assertScannerPosition(t, &s, Position{Offset: 2, Line: 1, Column: 2})
		}
	}
}

func TestScannerExplicitAndSplitNewlines(t *testing.T) {
	for _, newline := range []string{"\r\n", "\r", "\n"} {
		t.Run(newline, func(t *testing.T) {
			s := NewScanner([]byte(newline+" a"), SkipHorizontal)
			// Start at the line break without constructor skipping.
			if err := s.ReadNewline(); err != nil {
				t.Fatal(err)
			}
			assertScannerPosition(t, &s, Position{Offset: len(newline), Line: 2})
			s.SkipHorizontalSpace()
			assertScannerPosition(t, &s, Position{Offset: len(newline) + 1, Line: 2, Column: 1})
		})
	}

	s := NewScanner([]byte("first\r\nsecond\rlast"), SkipNone)
	s.SkipLine()
	assertScannerPosition(t, &s, Position{Offset: 7, Line: 2})
	s.SkipLine()
	assertScannerPosition(t, &s, Position{Offset: 14, Line: 3})
	s.SkipLine()
	assertScannerPosition(t, &s, Position{Offset: 18, Line: 3, Column: 4})
	if !s.EOF() {
		t.Fatal("skip on unterminated last line did not reach EOF")
	}
	s.SkipLine()
	assertScannerPosition(t, &s, Position{Offset: 18, Line: 3, Column: 4})

	for _, explicit := range []bool{false, true} {
		src := []byte("a\r\nb")
		s := NewScanner(src, SkipNone)
		first, err := s.Read(2)
		if err != nil {
			t.Fatal(err)
		}
		assertScannerSpan(t, first, src, 0, "a\r")
		assertScannerPosition(t, &s, Position{Offset: 2, Line: 2})
		if explicit {
			if err := s.ReadNewline(); err != nil {
				t.Fatal(err)
			}
		} else if err := s.Advance(1, false); err != nil {
			t.Fatal(err)
		}
		assertScannerPosition(t, &s, Position{Offset: 3, Line: 2})
		if b, err := s.ReadByte(); b != 'b' || err != nil {
			t.Fatalf("byte after split CRLF = (%q, %v)", b, err)
		}
		assertScannerPosition(t, &s, Position{Offset: 4, Line: 2, Column: 1})
	}
}

func TestScannerPositionedErrors(t *testing.T) {
	for _, tc := range []struct {
		name, tail string
		call       func(*Scanner) error
	}{
		{"member lookahead at EOF", "", func(s *Scanner) error { _, _, err := s.PeekMembers(ASCIIDigits()); return err }},
		{"delimiter lookahead at EOF", "", func(s *Scanner) error { _, _, err := s.PeekUntil(NewByteSet(",")); return err }},
		{"member read at EOF", "", func(s *Scanner) error { _, err := s.ReadMembers(ASCIIDigits()); return err }},
		{"single-byte read at EOF", "", func(s *Scanner) error { _, err := s.ReadByte(); return err }},
		{"member mismatch", "a", func(s *Scanner) error { _, err := s.ReadMembers(ASCIIDigits()); return err }},
		{"read beyond count", "a", func(s *Scanner) error { _, err := s.Read(2); return err }},
		{"advance beyond count", "a", func(s *Scanner) error { return s.Advance(2, false) }},
		{"negative read", "a", func(s *Scanner) error { _, err := s.Read(-1); return err }},
		{"negative advance", "a", func(s *Scanner) error { return s.Advance(-1, false) }},
		{"ordinary byte where newline is expected", "a", (*Scanner).ReadNewline},
		{"newline read at EOF", "", (*Scanner).ReadNewline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prefix = "first\r\nxy"
			const guard = "Z"
			backing := []byte(prefix + tc.tail + guard)
			s := NewScanner(backing[:len(prefix)+len(tc.tail)], SkipNone)
			if err := s.Advance(len(prefix), false); err != nil {
				t.Fatal(err)
			}
			want := Position{Offset: len(prefix), Line: 2, Column: 2}
			assertScannerError(t, tc.call(&s), want)
			assertScannerPosition(t, &s, want)
			if string(backing) != prefix+tc.tail+guard {
				t.Fatalf("input and neighbor changed to %q", backing)
			}
		})
	}
}

func TestScannerQuotedErrors(t *testing.T) {
	for _, tc := range []struct {
		name, input, adjacent string
		pairs                 []QuotePair
		errAt                 Position
	}{
		{"unrecognized opening", "q", "", []QuotePair{{Open: '"', Close: '"'}}, Position{Line: 1}},
		{"no pairs", "\"\"", "", nil, Position{Line: 1}},
		{"opening missing at EOF", "", "", []QuotePair{{Open: '"', Close: '"'}}, Position{Line: 1}},
		{"other quote type is not a close", "[x\"", "]", []QuotePair{{Open: '[', Close: ']'}, {Open: '"', Close: '"'}}, Position{Offset: 3, Line: 1, Column: 3}},
		{"unterminated with CRLF", "\"x\r\ny", "\"", []QuotePair{{Open: '"', Close: '"'}}, Position{Offset: 5, Line: 2, Column: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backing := []byte(tc.input + tc.adjacent)
			s := NewScanner(backing[:len(tc.input)], SkipNone)
			_, err := s.ReadQuoted(tc.pairs...)
			assertScannerError(t, err, tc.errAt)
			assertScannerPosition(t, &s, Position{Line: 1})
			if string(backing) != tc.input+tc.adjacent {
				t.Fatalf("input and neighbor changed to %q", backing)
			}
		})
	}

	t.Run("error text identifies operation and position without input", func(t *testing.T) {
		const marker = "SCANNER_PRIVATE_QUOTED_CONTENT"
		const input = "\"first\r\n" + marker
		s := NewScanner([]byte(input), SkipNone)
		_, err := s.ReadQuoted(QuotePair{Open: '"', Close: '"'})
		want := Position{Offset: len(input), Line: 2, Column: len(marker)}
		assertScannerError(t, err, want)
		assertScannerPosition(t, &s, Position{Line: 1})

		message := err.Error()
		for _, fragment := range []string{
			"read quoted span",
			fmt.Sprintf("byte %d", want.Offset),
			fmt.Sprintf("line %d", want.Line),
			fmt.Sprintf("column %d", want.Column),
		} {
			if !strings.Contains(message, fragment) {
				t.Errorf("error message %q is missing %q", message, fragment)
			}
		}
		if strings.Contains(message, marker) {
			t.Error("error message contains the quoted input marker")
		}
	})
}

func FuzzScannerCountedCursor(f *testing.F) {
	f.Add([]byte("ab,cd"), byte(','), uint16(2))
	f.Add([]byte("a\x00b\x00"), byte(0), uint16(3))
	f.Add([]byte("x\r\ny\r\nz\r"), byte('\n'), uint16(2))
	f.Add([]byte{}, byte(0), uint16(0))
	f.Fuzz(func(t *testing.T, data []byte, delimiter byte, count uint16) {
		if len(data) > 4096 {
			return
		}
		// Make an immediately adjacent delimiter visible to cap but not len.
		backing := append(bytes.Clone(data), delimiter)
		s := NewScanner(backing[:len(data)], SkipNone)
		delimiterIndex := bytes.IndexByte(data, delimiter)
		prefixLen := len(data)
		var following byte
		if delimiterIndex >= 0 {
			prefixLen, following = delimiterIndex, delimiter
		}

		peeked, next, err := s.PeekUntil(NewByteSet(string([]byte{delimiter})))
		if len(data) == 0 {
			assertScannerError(t, err, Position{Line: 1})
		} else if err != nil || next != following {
			t.Fatalf("peek following = (%02x, %v), want (%02x, nil)", next, err, following)
		}
		assertScannerSpan(t, peeked, backing, 0, string(data[:prefixLen]))
		assertScannerPosition(t, &s, Position{Line: 1})

		read := s.ReadUntilByte(delimiter)
		assertScannerSpan(t, read, backing, 0, string(data[:prefixLen]))
		assertScannerPosition(t, &s, positionOfTestPrefix(data[:prefixLen]))

		n := int(count) % (len(data) + 2)
		span, err := s.Read(n)
		if n > len(data)-prefixLen {
			assertScannerError(t, err, positionOfTestPrefix(data[:prefixLen]))
			assertScannerPosition(t, &s, positionOfTestPrefix(data[:prefixLen]))
		} else {
			if err != nil {
				t.Fatal(err)
			}
			assertScannerSpan(t, span, backing, prefixLen, string(data[prefixLen:prefixLen+n]))
			assertScannerPosition(t, &s, positionOfTestPrefix(data[:prefixLen+n]))
		}

		pos := s.Position()
		tail, err := s.Read(len(data) - pos.Offset)
		if err != nil {
			t.Fatal(err)
		}
		assertScannerSpan(t, tail, backing, pos.Offset, string(data[pos.Offset:]))
		assertScannerPosition(t, &s, positionOfTestPrefix(data))
		if !s.EOF() || !bytes.Equal(backing[:len(data)], data) || backing[len(data)] != delimiter {
			t.Fatalf("EOF = %t, input backing = %q, want %q followed by %02x", s.EOF(), backing, data, delimiter)
		}
	})
}

func BenchmarkScannerBorrowed(b *testing.B) {
	const field = "Example: Alpha\r\n\tBeta\r\n"
	src := []byte(field)
	src = src[:len(src):len(src)]
	letters := ASCIILetters()
	var scanner Scanner
	var name, first, second []byte
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		scanner = NewScanner(src, SkipContinuation)
		name = scanner.ReadUntilByte(':')
		if got, err := scanner.ReadByte(); got != ':' || err != nil {
			b.Fatalf("separator = (%q, %v)", got, err)
		}
		var err error
		if first, err = scanner.ReadMembers(letters); err != nil {
			b.Fatal(err)
		}
		if second, err = scanner.ReadMembers(letters); err != nil {
			b.Fatal(err)
		}
		if err := scanner.ReadNewline(); err != nil {
			b.Fatal(err)
		}
	}
	if string(name) != "Example" || string(first) != "Alpha" || string(second) != "Beta" || !scanner.EOF() {
		b.Fatalf("tokens = (%q, %q, %q), EOF = %t", name, first, second, scanner.EOF())
	}
}

func assertScannerSpan(t *testing.T, got, src []byte, start int, want string) {
	t.Helper()
	if string(got) != want || cap(got) != len(got) {
		t.Fatalf("span = %q, capacity = %d, want %q at capacity %d", got, cap(got), want, len(want))
	}
	if len(got) != 0 && &got[0] != &src[start] {
		t.Fatalf("span %q does not borrow from source offset %d", got, start)
	}
}

func assertScannerPosition(t *testing.T, scanner *Scanner, want Position) {
	t.Helper()
	if got := scanner.Position(); got != want {
		t.Fatalf("position = %+v, want %+v", got, want)
	}
}

func assertScannerError(t *testing.T, err error, want Position) {
	t.Helper()
	var scanErr *ScanError
	if !errors.As(err, &scanErr) || scanErr == nil || scanErr.Position != want {
		t.Fatalf("error = %v, want positioned ScanError at %+v", err, want)
	}
}

func positionOfTestPrefix(prefix []byte) Position {
	cr := bytes.Count(prefix, []byte("\r"))
	lf := bytes.Count(prefix, []byte("\n"))
	crlf := bytes.Count(prefix, []byte("\r\n"))
	newline := max(bytes.LastIndexByte(prefix, '\r'), bytes.LastIndexByte(prefix, '\n'))
	return Position{Offset: len(prefix), Line: 1 + cr + lf - crlf, Column: len(prefix) - 1 - newline}
}
