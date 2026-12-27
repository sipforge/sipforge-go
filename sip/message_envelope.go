package sip

import (
	"bytes"
	"errors"
	"slices"
)

type messageEnvelope struct {
	start   messageStartLine
	rows    []messageHeader
	payload []byte
	media   messageMediaType
	routing headerParseStorage
}

type messageParseSection uint8

const (
	messageParseEnvelope messageParseSection = iota
	messageParseRequestLine
	messageParseStatusLine
	messageParseHeader
)

type messageParseFailure struct {
	section      messageParseSection
	invalidValue bool
	line, column int
	header       []byte
	cause        error
}

func (e *messageEnvelope) reset() {
	clear(e.rows)
	e.routing.reset()
	*e = messageEnvelope{rows: e.rows[:0], routing: e.routing}
}

// parse reads a selected frame extent. The framing layer owns decisions about
// which source octets belong to the frame, including the body length.
func (e *messageEnvelope) parse(src []byte, folded *[]byte, report func(messageParseFailure)) *messageParseFailure {
	return e.parseWithRegistry(src, folded, nil, report)
}

func (e *messageEnvelope) parseWithRegistry(src []byte, folded *[]byte, registry *HeaderRegistry, report func(messageParseFailure)) (failure *messageParseFailure) {
	e.reset()
	*folded = (*folded)[:0]
	defer func() {
		if failure != nil {
			e.reset()
			*folded = (*folded)[:0]
		}
	}()

	start, rest, complete := bytes.Cut(src, []byte("\r\n"))
	section := messageParseRequestLine
	if isMessageStatusLine(start) {
		section = messageParseStatusLine
	}
	if !complete {
		return &messageParseFailure{section: section, line: 1, cause: errors.New("missing SIP start-line CRLF")}
	}
	if err := parseMessageStartLine(start, &e.start); err != nil {
		return &messageParseFailure{
			section: section, invalidValue: errors.Is(err, errMessageStatusValue), line: 1, cause: err,
		}
	}
	if len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
		return &messageParseFailure{section: section, line: 2, column: 1, cause: errors.New("unexpected SIP start-line fold")}
	}

	for line := 2; ; {
		if bytes.HasPrefix(rest, []byte("\r\n")) {
			if len(rest) > 2 {
				e.payload = slices.Clip(rest[2:])
				e.media = e.bodyMedia()
			}
			return nil
		}
		row, consumed, lines, err := scanMessageHeaderWithRegistry(rest, folded, registry)
		if consumed == 0 {
			return &messageParseFailure{section: messageParseEnvelope, line: line, cause: errors.New("missing complete SIP header section")}
		}
		if err == nil {
			e.rows, err = appendParsedHeader(e.rows, row, &e.routing)
		}
		if err != nil && report != nil {
			report(messageParseFailure{section: messageParseHeader, line: line, column: 1, header: row.name, cause: err})
		}
		rest = rest[consumed:]
		line += lines
	}
}

func (e *messageEnvelope) bodyMedia() messageMediaType {
	for _, row := range e.rows {
		if classifyMessageHeader(row.name) == messageHeaderContentType {
			if row.kind == messageHeaderContentType && row.entity != nil {
				return row.entity.media
			}
			if media, err := parseMessageMediaType(row.value); err == nil {
				return media
			}
		}
	}
	return messageMediaType{}
}

func (e *messageEnvelope) clone() messageEnvelope {
	clone := messageEnvelope{
		start:   e.start,
		rows:    make([]messageHeader, len(e.rows)),
		payload: bytes.Clone(e.payload),
		media:   e.media.clone(),
	}
	clone.start.method = bytes.Clone(e.start.method)
	clone.start.reason = bytes.Clone(e.start.reason)
	if target := e.start.targetURI(); target.isBare() {
		owned := target.clone()
		if owned.sip != nil {
			clone.start.sipTarget = sipURI(*owned.sip)
		} else {
			clone.start.otherTarget = *owned
		}
	}
	for i, row := range e.rows {
		clone.rows[i] = row.clone()
	}
	return clone
}

func (e *messageEnvelope) findHeaderByType(kind messageHeaderKind, start int) int {
	if start < 0 || start >= len(e.rows) {
		return -1
	}
	for i := start; i < len(e.rows); i++ {
		if e.rows[i].kind == kind {
			return i
		}
	}
	return -1
}

func (e *messageEnvelope) findHeaderByName(name, alternate []byte, start int) int {
	if start < 0 || start >= len(e.rows) {
		return -1
	}
	for i := start; i < len(e.rows); i++ {
		if e.rows[i].matchesPrimaryName(name) ||
			(len(alternate) > 0 && e.rows[i].matchesPrimaryName(alternate)) {
			return i
		}
	}
	return -1
}

func (e *messageEnvelope) removeHeaderByType(kind messageHeaderKind, start int) (messageHeader, bool) {
	index := e.findHeaderByType(kind, start)
	if index < 0 {
		return messageHeader{}, false
	}
	row := e.rows[index]
	e.rows = slices.Delete(e.rows, index, index+1)
	return row, true
}
