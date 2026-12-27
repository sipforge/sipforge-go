# Spec Delta

## Purpose

Define the standalone SIP message envelope, including its start line, ordered header rows, body, ownership and bounded serialization.

## ADDED Requirements

### Requirement: SIP envelope and structural parse

A message SHALL have one unfolded start line and zero or more header rows, separated from its optional body by an empty line. Each physical line SHALL use CRLF. Structural parsing SHALL accept a valid envelope without transaction-required fields. A malformed start line SHALL return no message and identify the physical line of the failure when diagnostics are requested.

#### Scenario: Parse a structurally valid request (handoff sip-message-envelope 1, 15–16)

- **WHEN** an envelope with a valid start line, generic rows and a CRLF empty line is supplied without transaction fields
- **THEN** the parser SHALL return the start line and ordered rows
- **AND** an invalid request version or response status SHALL return no message and identify the start-line context on line one
- **AND** an attempted start-line fold SHALL return no message and identify the continuation on line two

### Requirement: SIP request line and method identity

The request line SHALL contain a case-sensitive method token, one space, a bare absolute URI, one space and the SIP/2.0 version. The six base methods SHALL have distinct identities. Extension method identity SHALL compare token bytes exactly. Borrowed method tokens SHALL remain dependent on the input. Owning construction and cloning SHALL retain independent token bytes.

#### Scenario: Parse valid methods and targets (handoff sip-message-envelope 2–4)

- **WHEN** a caller supplies built-in and extension methods with SIP, SIPS or TEL request targets
- **THEN** the result SHALL expose the appropriate method and URI kinds
- **AND** a name-address, a missing scheme or an asterisk target SHALL fail
- **AND** an independent method copy SHALL survive reuse of the borrowed token storage

### Requirement: SIP response line and version

The SIP/2.0 token SHALL compare without ASCII case sensitivity and SHALL be written as `SIP/2.0`. A response status SHALL be three digits from 100 to 699 and surrounded by single ASCII spaces when written. Parsing SHALL skip horizontal reason separation and preserve the remaining reason bytes. Standalone status parsing SHALL accept the counted end as the line end. Default reason lookup SHALL return a mapped or fallback reason.

#### Scenario: Preserve the supplied response reason (handoff sip-message-envelope 5–8)

- **WHEN** a full or standalone response line carries a mixed-case version, status 200 and a supplied reason
- **THEN** the status SHALL be 200 and the reason SHALL preserve its interior whitespace, trailing whitespace and UTF-8 bytes
- **AND** an explicitly empty reason SHALL stay empty independent of the default reason lookup
- **AND** an unsupported version or nonnumeric status SHALL fail

### Requirement: Ordered generic header rows and lookup

An ordinary generic row SHALL preserve its spelling, value and order. The parser SHALL accept legal horizontal whitespace at the colon and unfold a physical continuation into one logical space under RFC 3261 with EID 7529. Type and stored-primary-name lookup SHALL start at an inclusive position. Name lookup SHALL fold ASCII case and support either of two names. Type removal SHALL remove only the first matching row.

#### Scenario: Inspect, find and remove rows (handoff sip-message-envelope 9–13)

- **WHEN** a caller parses repeated names, an empty value and a folded value, searches by name or type and removes one matching row
- **THEN** order, spelling, logical values and remaining repeated rows SHALL be observable
- **AND** an alternate name by itself SHALL not match a row whose stored primary name differs

### Requirement: Standalone generic field value

The caller SHALL be able to parse one counted generic value using a supplied field name and determine the consumed extent through its terminating CRLF when present.

#### Scenario: Parse a generic value followed by another row (handoff sip-message-envelope 17)

- **WHEN** a counted value has leading separator whitespace and ends with CRLF before a second header
- **THEN** the parser SHALL return the first logical field value and its counted extent independent of the next row

### Requirement: Borrowed envelope and independent edits

Both message parsers SHALL accept exactly the supplied span and leave it untouched. The scratch parser SHALL allow metadata reuse after its result is finished. A row edit SHALL own changed data and leave other borrowed values and sibling parses intact. Cloning SHALL independently preserve the current start line, ordered header rows, media description, and body.

#### Scenario: Edit and clone a borrowed message (handoff sip-message-envelope 20, 24–25)

- **WHEN** a caller parses an exact-length frame and a second view of the same input, edits one row, and clones the edited message
- **THEN** the edited message SHALL serialize directly and the second view and unchanged body SHALL retain their original bytes
- **AND** the clone SHALL survive reuse of both input and parser scratch

### Requirement: Counted bodies and copies

A parsed nonempty body SHALL expose all supplied entity octets and media components from Content-Type or `c`. An empty parsed entity SHALL have no body. A constructed counted body SHALL independently own its content and media description and SHALL accept zero octets. An application body copy SHALL use its duplication behavior and SHALL fail if an independent copy cannot be made.

#### Scenario: Preserve binary data and application copy semantics (handoff sip-message-envelope 21–23, 25–26)

- **WHEN** a selected extent contains body octets including a final zero or a caller constructs a counted or application body and independently copies it
- **THEN** the counted bytes and media parameters SHALL remain observable and the duplicate application value SHALL serialize independently
- **AND** a selected message with no body octets SHALL expose no parsed body even when Content-Type is explicit

### Requirement: Bounded write and entity metadata

Serialization SHALL write the start line, ordered generic rows, entity metadata, empty line and body into the supplied buffer. It SHALL return the wire byte count and append no terminator. It SHALL emit one Content-Length using the actual body count and one Content-Type when a nonempty body is sent. Consistent explicit metadata SHALL be written once in its supplied spelling.

#### Scenario: Encode and reparse a binary body (handoff sip-message-envelope 35–36)

- **WHEN** a request or response with generic rows and a binary entity is written to a sufficient destination and the counted result is reparsed
- **THEN** its body, status or request target, media information and generic row order SHALL survive
- **AND** the reported extent SHALL include a final zero body octet and leave bytes outside the supplied destination untouched

### Requirement: Capacity and application body output

The writer SHALL report a capacity failure for insufficient destination space and permit partial output on error. For application bodies it SHALL call the writer at most once, validate its reported count, and propagate failure. A capacity query SHALL use checked arithmetic to compute a sufficient bound without invoking the body writer. An unavailable bound SHALL be distinguishable from overflow.

#### Scenario: Size a writer and validate its result (handoff sip-message-envelope 37–38)

- **WHEN** a caller asks for a capacity bound or writes a body with known or unknown maximum size
- **THEN** a known sufficient bound SHALL allow writing without calling the body writer during sizing
- **AND** one bounded write SHALL use the actual successful count for Content-Length
- **AND** a short destination, writer error or impossible count SHALL fail without reporting a usable message extent
