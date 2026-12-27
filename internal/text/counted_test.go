package text

import (
	"bytes"
	"cmp"
	"errors"
	"io"
	"math"
	"strconv"
	"testing"
)

const asciiSpace = " \t\n\v\f\r"

func TestCountedViewsAndCopies(t *testing.T) {
	backing := []byte("a\x00b\x00SECOND")
	view := backing[:4:4]
	assigned := view
	owned := bytes.Clone(view)

	if !bytes.Equal(view, []byte("a\x00b\x00")) || !bytes.Equal(view[:0], nil) {
		t.Fatalf("counted views = %q and %q", view, view[:0])
	}
	backing[2] = 'X'
	if string(view) != "a\x00X\x00" || string(assigned) != "a\x00X\x00" || string(owned) != "a\x00b\x00" {
		t.Fatalf("views = %q and %q, clone = %q", view, assigned, owned)
	}
	for _, tc := range []struct {
		name  string
		limit int
		want  string
		n     int
	}{
		{"empty", 0, "!XXXXX?", 0},
		{"one byte", 1, "!aXXXX?", 1},
		{"prefix", 2, "!a\x00XXX?", 2},
		{"exact", 4, "!a\x00X\x00X?", 4},
		{"spare", 5, "!a\x00X\x00X?", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := []byte("!XXXXX?")
			n := copy(dst[1:1+tc.limit:1+tc.limit], view)
			if n != tc.n || string(dst) != tc.want {
				t.Fatalf("copy = %d, backing = %q, want %d and %q", n, dst, tc.n, tc.want)
			}
			if string(backing) != "a\x00X\x00SECOND" {
				t.Fatalf("source backing changed to %q", backing)
			}
		})
	}
}

func TestASCIIComparison(t *testing.T) {
	for _, tc := range []struct {
		name      string
		a, b      string
		limit     int
		raw, fold int
	}{
		{"case", "Ab", "ab", 2, -1, 0},
		{"zero limit", "a", "ab", 0, 0, 0},
		{"same prefix", "a", "ab", 1, 0, 0},
		{"shorter operand", "a", "ab", 2, -1, -1},
		{"after NUL", "a\x00z", "A\x00M", 3, 1, 1},
		{"final NUL", "a\x00", "A", 2, 1, 1},
		{"ASCII punctuation", "[", "{", 1, -1, -1},
		{"high bytes", "\xC4", "\xE4", 1, -1, -1},
		{"Unicode uppercase and lowercase", "Ä", "ä", 2, -1, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := []byte(tc.a), []byte(tc.b)
			a, b = a[:min(len(a), tc.limit)], b[:min(len(b), tc.limit)]
			if got := cmp.Compare(bytes.Compare(a, b), 0); got != tc.raw {
				t.Errorf("bytes.Compare(%q, %q) sign = %d, want %d", a, b, got, tc.raw)
			}
			if got := cmp.Compare(CompareFold(a, b), 0); got != tc.fold {
				t.Errorf("CompareFold(%q, %q) sign = %d, want %d", a, b, got, tc.fold)
			}
		})
	}
}

func TestTrimBorrowedASCII(t *testing.T) {
	for _, tc := range []struct {
		name      string
		trim      func([]byte, string) []byte
		src, want string
		start     int
	}{
		{"both", bytes.Trim, "\t a b\r\n", "a b", 2},
		{"left", bytes.TrimLeft, asciiSpace + "a\x00b\x00" + asciiSpace, "a\x00b\x00" + asciiSpace, len(asciiSpace)},
		{"right", bytes.TrimRight, asciiSpace + "a\x00b\x00" + asciiSpace, asciiSpace + "a\x00b\x00", 0},
		{"all six", bytes.Trim, asciiSpace, "", 0},
		{"empty", bytes.Trim, "", "", 0},
		{"Unicode whitespace retained", bytes.Trim, "\t\u00a0a\u00a0\n", "\u00a0a\u00a0", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backing := []byte(tc.src + "guard")
			input := backing[:len(tc.src):len(tc.src)]
			got := tc.trim(input, asciiSpace)
			if string(got) != tc.want || string(backing) != tc.src+"guard" {
				t.Fatalf("trim = %q, source backing = %q, want %q and %q", got, backing, tc.want, tc.src+"guard")
			}
			if len(got) > 0 && &got[0] != &input[tc.start] {
				t.Fatal("trimmed range does not share the expected source bytes")
			}
		})
	}
}

func TestFormatUnsignedCounted(t *testing.T) {
	for _, tc := range []struct {
		value uint64
		want  string
	}{
		{0, "0"},
		{7, "7"},
		{math.MaxUint64, "18446744073709551615"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			backing := bytes.Repeat([]byte{'!'}, len(tc.want)+2)
			dst := backing[1 : 1 : 1+len(tc.want)]
			got := strconv.AppendUint(dst, tc.value, 10)
			if string(got) != tc.want || string(backing) != "!"+tc.want+"!" {
				t.Fatalf("format = %q, backing = %q", got, backing)
			}
		})
	}
}

func TestByteSet(t *testing.T) {
	var set ByteSet
	for i := range 256 {
		if set.Has(byte(i)) {
			t.Fatalf("zero value contains %d", i)
		}
	}
	selected := []byte{0, 63, 64, 127, 128, 191, 192, 255}
	for _, b := range selected {
		set.Add(b)
		set.Add(b)
	}
	for i := range 256 {
		if got, want := set.Has(byte(i)), bytes.IndexByte(selected, byte(i)) >= 0; got != want {
			t.Errorf("Has(%d) = %t, want %t", i, got, want)
		}
	}
}

func TestEncodePercentBounds(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
		allowSpace      bool
		limit           int
		err             error
	}{
		{name: "escape space and percent", src: "a %", want: "a%20%25", limit: 7},
		{name: "keep allowed space", src: "a %", want: "a %25", allowSpace: true, limit: 5},
		{name: "exact", src: " ", want: "%20", limit: 3},
		{name: "short", src: " ", limit: 2, err: io.ErrShortBuffer},
		{name: "short for fully allowed source", src: "ab", limit: 1, err: io.ErrShortBuffer},
		{name: "short after literal prefix", src: "a ", limit: 3, err: io.ErrShortBuffer},
		{name: "empty", limit: 0},
		{name: "binary with spare room", src: "a\x00\xFF\x00", want: "a%00%FF%00", limit: 13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var allowed ByteSet
			for c := byte('a'); c <= 'z'; c++ {
				allowed.Add(c)
			}
			if tc.allowSpace {
				allowed.Add(' ')
			}
			src := []byte(tc.src + "GUARD")
			dst := bytes.Repeat([]byte{'!'}, tc.limit+2)
			n, err := EncodePercent(dst[1:1+tc.limit], src[:len(tc.src):len(tc.src)], allowed)
			if n != len(tc.want) || !errors.Is(err, tc.err) {
				t.Fatalf("encode = (%d, %v), want (%d, %v)", n, err, len(tc.want), tc.err)
			}
			want := "!" + tc.want + string(bytes.Repeat([]byte{'!'}, tc.limit+1-len(tc.want)))
			if string(dst) != want || string(src) != tc.src+"GUARD" {
				t.Fatalf("destination = %q, source = %q, want %q and %q", dst, src, want, tc.src+"GUARD")
			}
		})
	}
}

func TestPercentDecodeSpelling(t *testing.T) {
	for _, tc := range []struct {
		name, src, want, neighbor string
	}{
		{"hex case and plus", "%4A%4a%4b+", "JJK+", "guard"},
		{"nested percent", "%2520", "%20", "guard"},
		{"invalid hex pair", "a%QZb", "a%QZb", "guard"},
		{"partial pair next to another span", "a%4", "a%4", "1%20"},
		{"percent at end next to guard", "x%", "x%", "41"},
		{"binary", "a%00\x80%fF\x00", "a\x00\x80\xFF\x00", "guard"},
		{"no escapes", "a+b", "a+b", "guard"},
		{"empty", "", "", "guard"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adjacent := []byte(tc.src + tc.neighbor)
			inputs := [][]byte{
				[]byte(tc.src),
				adjacent[:len(tc.src)],
				adjacent[:len(tc.src):len(tc.src)],
			}
			for _, src := range inputs {
				dst := bytes.Repeat([]byte{'!'}, len(src)+2)
				n, err := DecodePercent(dst[1:1+len(src):1+len(src)], src)
				want := "!" + tc.want + string(bytes.Repeat([]byte{'!'}, len(src)+1-len(tc.want)))
				if err != nil || n != len(tc.want) || string(dst) != want {
					t.Fatalf("decode = (%d, %v), backing = %q, want length %d and backing %q", n, err, dst, len(tc.want), want)
				}
				if got := UnescapePercent(src); string(got) != tc.want {
					t.Errorf("unescape = %q, want %q", got, tc.want)
				}
				if string(src) != tc.src || string(adjacent) != tc.src+tc.neighbor {
					t.Fatalf("source = %q, adjacent backing = %q", src, adjacent)
				}
			}
		})
	}
}

func TestPercentDecodeStorage(t *testing.T) {
	src := []byte("a%20b")
	dst := []byte("!XXX?")
	n, err := DecodePercent(dst[1:4:4], src)
	if err != nil || n != 3 || string(dst) != "!a b?" {
		t.Fatalf("decode exact result capacity = (%d, %v), backing = %q", n, err, dst)
	}
	short := []byte("!XX?")
	n, err = DecodePercent(short[1:3], src)
	if !errors.Is(err, io.ErrShortBuffer) || n != 0 || string(short) != "!XX?" {
		t.Fatalf("decode short = (%d, %v), backing = %q", n, err, short)
	}

	owned := UnescapePercent(src)
	src[0] = 'X'
	if string(owned) != "a b" || string(dst) != "!a b?" {
		t.Fatalf("after source mutation, unescape = %q, destination backing = %q", owned, dst)
	}

	backing := []byte("a+bGUARD")
	input := backing[:3]
	borrowed := UnescapePercent(input)
	if len(borrowed) != 3 || cap(borrowed) != len(borrowed) || &borrowed[0] != &input[0] {
		t.Fatalf("unescaped borrow = %q, capacity = %d", borrowed, cap(borrowed))
	}
	backing[0] = 'X'
	if string(borrowed) != "X+b" || string(backing[3:]) != "GUARD" {
		t.Fatalf("borrow after source mutation = %q, neighbor = %q", borrowed, backing[3:])
	}
}

func TestPercentRoundTrip(t *testing.T) {
	var allowed ByteSet
	for c := byte('a'); c <= 'z'; c++ {
		allowed.Add(c)
	}
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	for _, src := range [][]byte{[]byte("a %"), all} {
		encoded := make([]byte, 3*len(src))
		n, err := EncodePercent(encoded, src, allowed)
		if err != nil {
			t.Fatal(err)
		}
		dst := make([]byte, len(src))
		n, err = DecodePercent(dst, encoded[:n:n])
		if err != nil || n != len(src) || !bytes.Equal(dst, src) {
			t.Fatalf("round trip = (%d, %v), decoded %q, want %q", n, err, dst, src)
		}
	}
}

func TestParseSignedDecimalPrefix(t *testing.T) {
	for _, tc := range []struct {
		input string
		value int64
		n     int
		err   error
	}{
		{" \t-007kg", -7, 6, nil},
		{"+5", 5, 2, nil},
		{"9\x007", 9, 1, nil},
		{"0", 0, 1, nil},
		{"", 0, 0, strconv.ErrSyntax},
		{"word", 0, 0, strconv.ErrSyntax},
		{"\v5", 0, 0, strconv.ErrSyntax},
		{" \t-", 0, 0, strconv.ErrSyntax},
		{"--5", 0, 0, strconv.ErrSyntax},
		{"-9223372036854775808", math.MinInt64, 20, nil},
		{"9223372036854775807", math.MaxInt64, 19, nil},
		{"9223372036854775808;x", math.MaxInt64, 19, strconv.ErrRange},
		{"\t-9223372036854775809;x", math.MinInt64, 21, strconv.ErrRange},
		{"999999999999999999999999999999:1", math.MaxInt64, 30, strconv.ErrRange},
	} {
		t.Run(strconv.Quote(tc.input), func(t *testing.T) {
			backing := []byte(tc.input + "7NEXT")
			src := backing[:len(tc.input)]
			value, n, err := ParseIntPrefix(src)
			if n != tc.n || !errors.Is(err, tc.err) || (!errors.Is(tc.err, strconv.ErrSyntax) && value != tc.value) {
				t.Errorf("parse = (%d, %d, %v), want (%d, %d, %v)", value, n, err, tc.value, tc.n, tc.err)
			}
			if string(backing) != tc.input+"7NEXT" {
				t.Errorf("input backing changed to %q", backing)
			}
		})
	}
}

func TestParseUnsignedDecimalPrefix(t *testing.T) {
	for _, tc := range []struct {
		input string
		value uint64
		n     int
		err   error
	}{
		{" \t007kg", 7, 5, nil},
		{"0", 0, 1, nil},
		{"18446744073709551615", math.MaxUint64, 20, nil},
		{" \t18446744073709551616!", math.MaxUint64, 22, strconv.ErrRange},
		{"00000000000000000000000000:1", 0, 26, nil},
		{"", 0, 0, strconv.ErrSyntax},
		{"word", 0, 0, strconv.ErrSyntax},
		{"-5", 0, 0, strconv.ErrSyntax},
		{"+5", 0, 0, strconv.ErrSyntax},
		{"\n5", 0, 0, strconv.ErrSyntax},
	} {
		t.Run(strconv.Quote(tc.input), func(t *testing.T) {
			src := []byte(tc.input)
			value, n, err := ParseUintPrefix(src[:len(src):len(src)])
			if n != tc.n || !errors.Is(err, tc.err) || (!errors.Is(tc.err, strconv.ErrSyntax) && value != tc.value) {
				t.Errorf("parse = (%d, %d, %v), want (%d, %d, %v)", value, n, err, tc.value, tc.n, tc.err)
			}
			if string(src) != tc.input {
				t.Errorf("input changed to %q", src)
			}
		})
	}
}

func BenchmarkCountedText(b *testing.B) {
	const rawText = " \tVia\x00p SIP/2.0 UDP\x00branch=one\x00"
	const encodedText = " \tVia%00p SIP/2.0 UDP%00branch=one%00"
	raw := []byte(rawText)
	raw = raw[:len(raw):len(raw)]
	encoded := []byte(encodedText)
	encoded = encoded[:len(encoded):len(encoded)]

	b.Run("trim-borrowed", func(b *testing.B) {
		b.SetBytes(int64(len(raw)))
		b.ReportAllocs()
		var result []byte
		for b.Loop() {
			result = bytes.Trim(raw, asciiSpace)
		}
		if string(result) != rawText[2:] {
			b.Fatalf("trim = %q", result)
		}
	})
	b.Run("unescape-borrowed", func(b *testing.B) {
		b.SetBytes(int64(len(raw)))
		b.ReportAllocs()
		var result []byte
		for b.Loop() {
			result = UnescapePercent(raw)
		}
		if string(result) != rawText {
			b.Fatalf("unescape = %q", result)
		}
	})
	b.Run("clone-owned", func(b *testing.B) {
		b.SetBytes(int64(len(raw)))
		b.ReportAllocs()
		var result []byte
		for b.Loop() {
			result = bytes.Clone(raw)
		}
		if string(result) != rawText {
			b.Fatalf("clone = %q", result)
		}
	})
	b.Run("decode-caller-storage", func(b *testing.B) {
		b.SetBytes(int64(len(encoded)))
		b.ReportAllocs()
		dst := make([]byte, len(raw))
		var n int
		var err error
		for b.Loop() {
			n, err = DecodePercent(dst, encoded)
		}
		if err != nil || n != len(raw) || string(dst) != rawText {
			b.Fatalf("decode = (%d, %v), destination = %q", n, err, dst)
		}
	})
	b.Run("unescape-owned", func(b *testing.B) {
		b.SetBytes(int64(len(encoded)))
		b.ReportAllocs()
		var result []byte
		for b.Loop() {
			result = UnescapePercent(encoded)
		}
		if string(result) != rawText {
			b.Fatalf("unescape = %q", result)
		}
	})
}
