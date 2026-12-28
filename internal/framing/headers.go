// Package framing provides counted SIP header operations shared by UDP and streams.
package framing

import (
	"bytes"

	"github.com/sipforge/sipforge-go/internal/text"
)

// Kind identifies framing failures shared with the public SIP codec.
type Kind uint8

const (
	FrameIncomplete Kind = iota + 1
	FrameMissingLength
	FrameInvalidLength
	FrameTooLarge
	FrameTruncated
	FrameInvalidMode
	FrameInvalidLimits
)

// Separator ends the SIP header section.
const Separator = "\r\n\r\n"

// Limits resolves defaults and caps the header budget at the frame budget.
func Limits(header, frame int) (headerLimit, frameLimit int, ok bool) {
	if header < 0 || frame < 0 {
		return 0, 0, false
	}
	if header == 0 {
		header = 64 << 10
	}
	if frame == 0 {
		frame = 1 << 20
	}
	return min(header, frame), frame, true
}

// IsContentLengthName matches the full or compact name under ASCII folding.
func IsContentLengthName(name []byte) bool {
	return text.CompareFold(name, []byte("Content-Length")) == 0 || text.CompareFold(name, []byte("l")) == 0
}

// HeaderExtent reports the logical row end, consumed count and physical lines.
func HeaderExtent(src []byte, allowCountedEnd bool) (end, consumed, lines int) {
	for offset := 0; ; {
		physicalEnd := bytes.Index(src[offset:], []byte("\r\n"))
		if physicalEnd < 0 {
			if allowCountedEnd {
				return len(src), len(src), lines
			}
			return 0, 0, 0
		}
		end = offset + physicalEnd
		offset = end + 2
		lines++
		if offset == len(src) || (src[offset] != ' ' && src[offset] != '\t') {
			return end, offset, lines
		}
	}
}

// ContentLength reads the strict field from complete headers, including the
// last physical header CRLF and excluding the final empty line.
func ContentLength(headers []byte, maxBody int) (int, bool, Kind) {
	_, headers, _ = bytes.Cut(headers, []byte("\r\n"))
	var length int
	var present bool
	var failure Kind
	for len(headers) != 0 {
		end, consumed, _ := HeaderExtent(headers, false)
		if consumed == 0 {
			return 0, false, FrameInvalidLength
		}
		name, value, hasColon := bytes.Cut(headers[:end], []byte(":"))
		headers = headers[consumed:]
		if !hasColon || !IsContentLengthName(bytes.TrimRight(name, " \t")) {
			continue
		}
		if present {
			return 0, false, FrameInvalidLength
		}
		present = true
		length, failure = parseFrameContentLength(value, maxBody)
		if failure == FrameInvalidLength {
			return 0, false, failure
		}
	}
	return length, present, failure
}

func parseFrameContentLength(value []byte, maxBody int) (int, Kind) {
	value = ContentLengthValue(value)
	if len(value) == 0 {
		return 0, FrameInvalidLength
	}
	var length int
	var tooLarge bool
	quotient, remainder := maxBody/10, maxBody%10
	for _, b := range value {
		if b < '0' || b > '9' {
			return 0, FrameInvalidLength
		}
		if tooLarge {
			continue
		}
		digit := int(b - '0')
		if length > quotient || length == quotient && digit > remainder {
			tooLarge = true
			continue
		}
		length = length*10 + digit
	}
	if tooLarge {
		return 0, FrameTooLarge
	}
	return length, 0
}

// ContentLengthValue removes only the leading whitespace permitted by
// HCOLON. EID 7529 permits one leading CRLF followed by horizontal space.
// The caller validates the contiguous digits and the supported count range.
func ContentLengthValue(raw []byte) []byte {
	value, folded := bytes.CutPrefix(raw, []byte("\r\n"))
	if folded && (len(value) == 0 || value[0] != ' ' && value[0] != '\t') {
		return nil
	}
	value = bytes.TrimLeft(value, " \t")
	if len(value) != 0 && (value[len(value)-1] == ' ' || value[len(value)-1] == '\t') {
		return nil
	}
	return value
}
