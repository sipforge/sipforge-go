package sip

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

type multipartDelimiter struct {
	start  int
	next   int
	closed bool
}

func parseMultipartValue(src []byte, media messageMediaType) (*Multipart, error) {
	boundary, err := multipartBoundary(media)
	if err != nil {
		return nil, err
	}
	var markerStorage [72]byte
	marker := append(append(markerStorage[:0], '-', '-'), boundary...)
	first, ok := nextMultipartDelimiter(src, marker, 0)
	if !ok || first.closed {
		return nil, errors.New("missing initial MIME multipart delimiter")
	}

	result := &Multipart{media: media, boundary: slices.Clip(boundary), raw: slices.Clip(src)}
	for start := first.next; ; {
		next, ok := nextMultipartDelimiter(src, marker, start)
		if !ok {
			return nil, errors.New("missing closing MIME multipart delimiter")
		}
		if next.start-start < 2 {
			return nil, errors.New("missing CRLF before MIME multipart delimiter")
		}
		if len(result.parts) == maxMultipartParts {
			return nil, errors.New("too many MIME multipart parts")
		}
		// The CRLF before a delimiter belongs to the delimiter. Any CRLF
		// before that one remains available to the part headers or payload.
		end := next.start - 2
		part, err := parseMultipartPart(result, src[start:end:end])
		if err != nil {
			return nil, fmt.Errorf("MIME multipart part %d: %w", len(result.parts)+1, err)
		}
		result.parts = append(result.parts, part)
		if next.closed {
			return result, nil
		}
		start = next.next
	}
}

// nextMultipartDelimiter starts on a physical line and never interprets an
// occurrence within the line as framing.
func nextMultipartDelimiter(src, marker []byte, start int) (multipartDelimiter, bool) {
	for start < len(src) {
		line, _, crlf := bytes.Cut(src[start:], []byte("\r\n"))
		if suffix, matched := bytes.CutPrefix(line, marker); matched {
			padding, closed := bytes.CutPrefix(suffix, []byte("--"))
			if (crlf || closed) && len(bytes.Trim(padding, " \t")) == 0 {
				next := start + len(line)
				if crlf {
					next += 2
				}
				return multipartDelimiter{start: start, next: next, closed: closed}, true
			}
		}
		if !crlf {
			break
		}
		start += len(line) + 2
	}
	return multipartDelimiter{}, false
}

func parseMultipartPart(owner *Multipart, src []byte) (*MultipartPart, error) {
	part := &MultipartPart{owner: owner}
	var media messageMediaType
	var hasType bool
	var payload []byte
	limit := min(len(src), maxMultipartPartHeaderBytes)
	for offset := 0; offset < len(src); {
		if offset >= limit {
			return nil, errors.New("MIME part headers exceed their byte limit")
		}
		remaining := src[offset:limit:limit]
		if bytes.HasPrefix(remaining, []byte("\r\n")) {
			payload = slices.Clip(src[offset+2:])
			break
		}
		end, consumed, _ := messageHeaderExtent(remaining, false)
		if consumed == 0 {
			if limit < len(src) {
				return nil, errors.New("MIME part headers exceed their byte limit")
			}
			return nil, errors.New("unterminated MIME part header")
		}
		header, err := parseMultipartHeader(remaining[:end:end])
		if err != nil {
			return nil, err
		}
		if text.CompareFold(header.name, []byte("Content-Type")) == 0 {
			if hasType {
				return nil, errors.New("repeated MIME part Content-Type")
			}
			media, err = parseMultipartMediaType(header.value)
			if err != nil {
				return nil, fmt.Errorf("invalid MIME part Content-Type: %w", err)
			}
			hasType = true
		}
		part.headers = append(part.headers, header)
		offset += consumed
	}
	part.body = &Body{value: messageBody{media: media, content: payload}, borrowed: true}
	return part, nil
}

func parseMultipartHeader(row []byte) (Header, error) {
	name, value, found := bytes.Cut(row, []byte(":"))
	if !found || !validMultipartFieldName(name) {
		return Header{}, errors.New("invalid MIME part field name")
	}
	value, err := unfoldMultipartFieldValue(name, value)
	if err != nil {
		return Header{}, err
	}
	value = bytes.TrimLeft(value, " \t")
	if !validMultipartFieldValue(name, value) {
		return Header{}, errors.New("invalid MIME part field value")
	}
	return Header{
		kind:  messageHeaderGeneric,
		name:  slices.Clip(name),
		value: slices.Clip(value),
	}, nil
}

// MIME unfolding removes CRLF while retaining the surrounding whitespace.
// Ordinary fields on one line still borrow their input bytes.
func unfoldMultipartFieldValue(name, raw []byte) ([]byte, error) {
	before, remaining, folded := bytes.Cut(raw, []byte("\r\n"))
	if !folded {
		return raw, nil
	}
	contentType := text.CompareFold(name, []byte("Content-Type")) == 0
	var quotes headerQuoteState
	normalized := make([]byte, 0, len(raw)-2)
	for folded {
		if contentType {
			for _, b := range before {
				quotes.consume(b)
			}
			if quotes.escaped {
				return nil, errors.New("MIME Content-Type quoted pair cannot cross a physical line")
			}
		}
		normalized = append(normalized, before...)
		before, remaining, folded = bytes.Cut(remaining, []byte("\r\n"))
	}
	return append(normalized, before...), nil
}

func validMultipartFieldName(name []byte) bool {
	if len(name) == 0 {
		return false
	}
	for _, b := range name {
		if b < '!' || b > '~' || b == ':' {
			return false
		}
	}
	return true
}

func validMultipartFieldValue(name, value []byte) bool {
	for _, b := range value {
		if b > 0x7f {
			return false
		}
	}
	if text.CompareFold(name, []byte("Content-Type")) == 0 {
		return validHeaderFieldValue(messageHeaderContentType, value)
	}
	return validMessageHeaderValue(value)
}
