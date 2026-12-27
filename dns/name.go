package dns

import (
	"fmt"
	"sort"
)

const (
	maxLabelSize   = 63
	maxWireName    = 255
	pointerAddress = 1 << 14
)

// The cache contains only suffixes that a DNS pointer can address and are
// already validated. Its next offset keeps the original local extent
// available if a subsequent name points at the suffix.
type nameDecoder struct {
	wire          []byte
	suffixes      map[int]decodedSuffix
	opaqueExtents []opaqueNameExtent
}

type opaqueNameExtent struct{ start, end int }

type decodedSuffix struct {
	text     string
	wireSize int
	next     int
}

type suffixPoint struct {
	offset   int
	textAt   int
	expanded int
	next     int
}

func (d *nameDecoder) decode(start, end int, compressed bool) (string, int, error) {
	if start < packetHeaderSize || end < start || end > len(d.wire) {
		return "", 0, ErrInvalidPacket
	}
	var localPoints [16]suffixPoint
	points := localPoints[:0]
	var localText [maxWireName]byte
	name := localText[:0]
	cursor, next, expanded, segment := start, 0, 0, 0
	occurrence := start
	for {
		if cursor >= end {
			return "", 0, nameExtentError(occurrence != start)
		}
		head := int(d.wire[cursor])
		if cursor < pointerAddress {
			points = append(points, suffixPoint{offset: cursor, textAt: len(name), expanded: expanded})
		}
		switch {
		case head == 0:
			expanded++
			if next == 0 {
				next = cursor + 1
			}
			return d.finish(name, points, expanded, next, segment, cursor+1)
		case head <= maxLabelSize:
			if head > end-cursor-1 {
				return "", 0, nameExtentError(occurrence != start)
			}
			expanded += head + 1
			if expanded >= maxWireName {
				return "", 0, fmt.Errorf("%w: expanded DNS name exceeds its limit", ErrInvalidPacket)
			}
			name = appendPresentationLabel(name, d.wire[cursor+1:cursor+1+head])
			name = append(name, '.')
			cursor += head + 1
		case head >= 0xc0 && compressed:
			if end-cursor < 2 {
				return "", 0, nameExtentError(occurrence != start)
			}
			target := (head&0x3f)<<8 | int(d.wire[cursor+1])
			// The referenced name must end before this occurrence, including
			// any literal labels preceding its compression pointer.
			if target < packetHeaderSize || target >= occurrence {
				return "", 0, fmt.Errorf("%w: DNS pointer must name an earlier occurrence", ErrInvalidPacket)
			}
			pointerEnd := cursor + 2
			if next == 0 {
				next = pointerEnd
			}
			if suffix, exists := d.suffixes[target]; exists && suffix.next <= occurrence {
				expanded += suffix.wireSize
				name = append(name, suffix.text...)
				return d.finish(name, points, expanded, next, segment, pointerEnd)
			}
			previousEnd := d.opaqueNameEnd(target)
			if previousEnd == 0 {
				return "", 0, fmt.Errorf("%w: DNS pointer target is outside earlier names and opaque data", ErrInvalidPacket)
			}
			markNameSegment(points[segment:], pointerEnd)
			segment = len(points)
			end, cursor, occurrence = min(occurrence, previousEnd), target, target
		default:
			return "", 0, fmt.Errorf("%w: invalid DNS label or disallowed compression", ErrInvalidPacket)
		}
	}
}

func nameExtentError(earlier bool) error {
	if earlier {
		return fmt.Errorf("%w: DNS pointer target exceeds an earlier occurrence", ErrInvalidPacket)
	}
	return ErrShortPacket
}

func (d *nameDecoder) recordOpaqueExtent(start, end int) {
	if start < end && start < pointerAddress {
		d.opaqueExtents = append(d.opaqueExtents, opaqueNameExtent{start: start, end: end})
	}
}

// Some opaque records contain names, for example the exchange in MX RDATA.
// Extents come from completed records in wire order. Consult them only when
// a later compression pointer addresses an otherwise unknown suffix.
func (d *nameDecoder) opaqueNameEnd(offset int) int {
	i := sort.Search(len(d.opaqueExtents), func(i int) bool { return d.opaqueExtents[i].end > offset })
	if i == len(d.opaqueExtents) || offset < d.opaqueExtents[i].start {
		return 0
	}
	return d.opaqueExtents[i].end
}

func (d *nameDecoder) finish(name []byte, points []suffixPoint, expanded, next, segment, segmentEnd int) (string, int, error) {
	if expanded > maxWireName {
		return "", 0, fmt.Errorf("%w: expanded DNS name exceeds its limit", ErrInvalidPacket)
	}
	markNameSegment(points[segment:], segmentEnd)
	text := string(name)
	if len(points) != 0 && d.suffixes == nil {
		d.suffixes = make(map[int]decodedSuffix)
	}
	for _, point := range points {
		d.suffixes[point.offset] = decodedSuffix{
			text: text[point.textAt:], wireSize: expanded - point.expanded, next: point.next,
		}
	}
	if text != "" {
		text = text[:len(text)-1]
	}
	return text, next, nil
}

func markNameSegment(points []suffixPoint, next int) {
	for i := range points {
		points[i].next = next
	}
}

func foldNameOctet(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + 'a' - 'A'
	}
	return b
}

func appendPresentationLabel(dst, label []byte) []byte {
	for _, b := range label {
		if b >= '!' && b <= '~' && b != '.' && b != '\\' {
			dst = append(dst, b)
			continue
		}
		dst = append(dst, '\\', '0'+b/100, '0'+b/10%10, '0'+b%10)
	}
	return dst
}

func encodeQueryName(dst *[maxWireName]byte, name string) (int, error) {
	if name == "." {
		return 1, nil
	}
	label, cursor := 0, 1
	for i := 0; i < len(name); i++ {
		b := name[i]
		if b == '.' {
			if label+1 == cursor {
				return 0, ErrInvalidName
			}
			dst[label] = byte(cursor - label - 1)
			if i+1 == len(name) {
				return cursor + 1, nil
			}
			label = cursor
			cursor++
			continue
		}
		if cursor >= len(dst)-1 || cursor-label-1 == maxLabelSize {
			return 0, ErrInvalidName
		}
		if b == '\\' {
			var err error
			b, i, err = decodeNameEscape(name, i+1)
			if err != nil {
				return 0, err
			}
		}
		dst[cursor] = b
		cursor++
	}
	if label+1 == cursor {
		return 0, ErrInvalidName
	}
	dst[label] = byte(cursor - label - 1)
	return cursor + 1, nil
}

func decodeNameEscape(name string, first int) (byte, int, error) {
	if first >= len(name) {
		return 0, 0, ErrInvalidName
	}
	b := name[first]
	if b < '0' || b > '9' {
		return b, first, nil
	}
	if len(name)-first < 3 {
		return 0, 0, ErrInvalidName
	}
	number := 0
	for j := first; j < first+3; j++ {
		if name[j] < '0' || name[j] > '9' {
			return 0, 0, ErrInvalidName
		}
		number = number*10 + int(name[j]-'0')
	}
	if number > 255 {
		return 0, 0, ErrInvalidName
	}
	return byte(number), first + 2, nil
}
