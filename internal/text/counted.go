// Package text provides shared operations over counted byte ranges.
package text

import (
	"cmp"
	"io"
	"slices"
	"strconv"
)

// ByteSet represents a set of bytes. Its zero value is empty.
type ByteSet [4]uint64

// Add includes b in the set.
func (s *ByteSet) Add(b byte) {
	s[b/64] |= uint64(1) << (b % 64)
}

// Has reports whether b is in the set.
func (s ByteSet) Has(b byte) bool {
	return s[b/64]&(uint64(1)<<(b%64)) != 0
}

// EncodePercent copies allowed bytes and writes other bytes as uppercase
// percent escapes. It returns the number of bytes written. The destination
// and source must not overlap. If the destination is too short, EncodePercent
// returns zero and io.ErrShortBuffer without writing.
func EncodePercent(dst, src []byte, allowed ByteSet) (int, error) {
	if len(dst) < len(src) {
		return 0, io.ErrShortBuffer
	}
	if len(dst)/3 < len(src) {
		extra := len(dst) - len(src)
		for _, b := range src {
			if !allowed.Has(b) {
				if extra < 2 {
					return 0, io.ErrShortBuffer
				}
				extra -= 2
			}
		}
	}

	const hex = "0123456789ABCDEF"
	n := 0
	for _, b := range src {
		if allowed.Has(b) {
			dst[n] = b
			n++
			continue
		}
		dst[n] = '%'
		dst[n+1] = hex[b>>4]
		dst[n+2] = hex[b&0x0f]
		n += 3
	}
	return n, nil
}

// DecodePercent writes src with each valid percent escape decoded once.
// Other bytes pass through unchanged. It returns the number of bytes written.
// The destination and source must not overlap. If the destination is too short,
// DecodePercent returns zero and io.ErrShortBuffer without writing.
func DecodePercent(dst, src []byte) (int, error) {
	if len(dst) < len(src) && len(dst) < percentDecodedLen(src) {
		return 0, io.ErrShortBuffer
	}
	return decodePercent(dst, src), nil
}

// UnescapePercent decodes valid percent escapes once. It returns a read-only
// view backed by src if nothing was transformed, or a fresh slice otherwise.
// The view remains valid while the input bytes stay unchanged.
func UnescapePercent(src []byte) []byte {
	n := percentDecodedLen(src)
	if n == len(src) {
		return slices.Clip(src)
	}
	dst := make([]byte, n)
	decodePercent(dst, src)
	return dst
}

func percentDecodedLen(src []byte) int {
	n := len(src)
	for i := 0; i < len(src)-2; i++ {
		if _, ok := percentOctet(src[i:]); ok {
			n -= 2
			i += 2
		}
	}
	return n
}

func decodePercent(dst, src []byte) int {
	n := 0
	for len(src) > 0 {
		b := src[0]
		if decoded, ok := percentOctet(src); ok {
			b = decoded
			src = src[2:]
		}
		dst[n] = b
		n++
		src = src[1:]
	}
	return n
}

func percentOctet(src []byte) (byte, bool) {
	if len(src) < 3 || src[0] != '%' {
		return 0, false
	}
	hi, lo := hexDigit(src[1]), hexDigit(src[2])
	return hi<<4 | lo, hi < 16 && lo < 16
}

func hexDigit(b byte) byte {
	switch {
	case '0' <= b && b <= '9':
		return b - '0'
	case 'A' <= b && b <= 'F':
		return b - 'A' + 10
	case 'a' <= b && b <= 'f':
		return b - 'a' + 10
	default:
		return 16
	}
}

// CompareFold compares a and b lexicographically after folding ASCII
// uppercase letters to lowercase. It returns -1, 0 or +1 according to their
// relative order.
func CompareFold(a, b []byte) int {
	for i := range min(len(a), len(b)) {
		x, y := a[i], b[i]
		if x != y {
			if order := cmp.Compare(foldASCII(x), foldASCII(y)); order != 0 {
				return order
			}
		}
	}
	return cmp.Compare(len(a), len(b))
}

func foldASCII(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// ParseIntPrefix parses a signed decimal digit run after optional spaces and
// tabs and an optional sign. The consumed count includes that leading space,
// any sign and all digits. A syntax error consumes zero bytes. A range error
// returns the clamped value and consumes the entire prefix.
func ParseIntPrefix(src []byte) (int64, int, error) {
	start, end := decimalPrefix(src, true)
	if end == 0 {
		return 0, 0, strconv.ErrSyntax
	}
	value, err := strconv.ParseInt(string(src[start:end]), 10, 64)
	return value, end, err
}

// ParseUintPrefix parses an unsigned decimal digit run after optional spaces
// and tabs. A sign is a syntax error. The consumed count includes leading
// whitespace and all digits. A syntax error consumes zero bytes. A range error
// returns the clamped value and consumes the entire prefix.
func ParseUintPrefix(src []byte) (uint64, int, error) {
	start, end := decimalPrefix(src, false)
	if end == 0 {
		return 0, 0, strconv.ErrSyntax
	}
	value, err := strconv.ParseUint(string(src[start:end]), 10, 64)
	return value, end, err
}

func decimalPrefix(src []byte, signed bool) (start, end int) {
	for start < len(src) && (src[start] == ' ' || src[start] == '\t') {
		start++
	}
	firstDigit := start
	if signed && firstDigit < len(src) && (src[firstDigit] == '+' || src[firstDigit] == '-') {
		firstDigit++
	}
	end = firstDigit
	for end < len(src) && '0' <= src[end] && src[end] <= '9' {
		end++
	}
	if end == firstDigit {
		return 0, 0
	}
	return start, end
}
