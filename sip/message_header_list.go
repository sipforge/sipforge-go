package sip

import "bytes"

// HeaderListOptions configures recovery during standalone field parsing.
type HeaderListOptions struct {
	// StopOnError returns the supplied rows and valid prefix on the first
	// malformed row. The default skips a malformed row and continues.
	StopOnError bool
	// Diagnostic receives errors synchronously in encounter order. When nil,
	// a configured Parser may supply its diagnostic.
	Diagnostic func(*ParseError)
}

// ParseHeaderList appends typed or generic rows to dst. It accepts CRLF and
// a final complete counted row. An ampersand separates adjacent supported
// numeric fields. Returned rows may borrow src. Keep it stable while using
// those rows or their views, or clone them to own their data.
func ParseHeaderList(dst []Header, src []byte, options HeaderListOptions) ([]Header, error) {
	var parser Parser
	return parser.ParseHeaderList(dst, src, options)
}

// ParseHeaderList appends rows using the configured registry. For registered
// fields an unquoted ampersand followed by a field name and colon starts the
// next row. The result and recovery follow the package-level ParseHeaderList.
func (p *Parser) ParseHeaderList(dst []Header, src []byte, options HeaderListOptions) ([]Header, error) {
	registry := p.headerRegistry()
	if options.Diagnostic == nil && p != nil {
		options.Diagnostic = p.diagnostic
	}
	var folded []byte
	var projected []messageHeader
	for line := 1; len(src) > 0; {
		if rest, ok := bytes.CutPrefix(src, []byte("\r\n")); ok {
			src = rest
			line++
			continue
		}
		end, consumed, lines := messageHeaderExtent(src, true)
		// Discover the CRLF extent once even when a physical line contains
		// many fields separated by ampersands.
		raw := src[:end:end]
		itemLine, column := line, 1
		for {
			item := raw
			split := numericHeaderListSeparator(raw)
			if split < 0 && registry != nil {
				split = registeredHeaderListSeparator(raw, registry)
			}
			if split >= 0 {
				item = bytes.TrimRight(raw[:split:split], " \t")
			}
			row, err := parseCountedHeaderRow(item, &folded, registry)
			if err == nil {
				projected, err = appendParsedHeader(projected[:0], row, nil)
			}
			if err == nil {
				for _, parsed := range projected {
					dst = append(dst, Header(parsed))
				}
				clear(projected)
			} else if options.StopOnError || options.Diagnostic != nil {
				failure := messageParseFailure{
					section: messageParseHeader, line: itemLine, column: column, header: row.name, cause: err,
				}.public()
				if options.Diagnostic != nil {
					options.Diagnostic(failure)
				}
				if options.StopOnError {
					return dst, failure
				}
			}
			if split < 0 {
				break
			}
			itemLine += bytes.Count(item, []byte("\r\n"))
			column = 0
			raw = bytes.TrimLeft(raw[split+1:], " \t")
		}
		src = src[consumed:]
		line += lines
	}
	return dst, nil
}

func registeredHeaderListSeparator(src []byte, registry *HeaderRegistry) int {
	name, value, found := bytes.Cut(src, []byte(":"))
	if !found || registry.lookup(bytes.TrimRight(name, " \t")) == nil {
		return -1
	}
	var quote headerQuoteState
	for i, b := range value {
		if quote.consume(b) || quote.quoted || b != '&' {
			continue
		}
		next := bytes.TrimLeft(value[i+1:], " \t")
		nextName, rest := takeMessageMediaToken(next)
		if len(nextName) != 0 && bytes.HasPrefix(bytes.TrimLeft(rest, " \t"), []byte(":")) {
			return len(name) + 1 + i
		}
	}
	return -1
}

func numericHeaderListSeparator(src []byte) int {
	name, value, found := bytes.Cut(src, []byte(":"))
	if !found || !isEntityNumber(classifyMessageHeader(bytes.TrimRight(name, " \t"))) {
		return -1
	}
	amp := bytes.IndexByte(value, '&')
	if amp < 0 {
		return -1
	}
	nextName, _, found := bytes.Cut(value[amp+1:], []byte(":"))
	if !found || !isEntityNumber(classifyMessageHeader(bytes.Trim(nextName, " \t"))) {
		return -1
	}
	return len(name) + 1 + amp
}
