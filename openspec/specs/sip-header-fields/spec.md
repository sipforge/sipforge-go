# sip-header-fields Specification

## Purpose
Define the values, ownership and wire behavior of SIP header fields, beginning with generic rows.

## Requirements

### Requirement: Generic fallback and value construction

An ordinary unregistered header SHALL retain its supplied name and unsplit text value as a generic field. The caller SHALL be able to construct generic string, unsigned decimal and ordered comma-and-space list values.

#### Scenario: Preserve an unknown row and construct a numeric row (handoff sip-header-fields 39–40)

- **WHEN** a caller parses an ordinary unregistered field containing commas or writes a constructed unsigned generic field
- **THEN** the parsed field SHALL retain its spelling and unsplit value
- **AND** the written number SHALL be represented by its decimal digits and parse back as a generic value

### Requirement: Generic field ownership and copies

An owning generic field SHALL capture independent name and value bytes. A borrowed field SHALL depend on stable input. A deep copy SHALL keep independent name and value bytes and a shallow copy SHALL preserve the dependency on the original bytes.

#### Scenario: Read a copied value after source reuse (handoff sip-header-fields 41–42)

- **WHEN** a caller constructs an owning field or deeply copies a borrowed field, then overwrites the original source
- **THEN** the independent value SHALL still encode its original name and value
- **AND** a shallow copy SHALL remain usable while its shared bytes remain stable

### Requirement: Typed routing rows and order

The parser SHALL recognize the routing fields and their supported compact names under ASCII folding. It SHALL retain valid repeated From, To, Call-ID and CSeq rows structurally. It SHALL expand Contact, Route, Record-Route and Via lists in encounter order and treat quoted commas as data. The writer SHALL emit each typed list entry as a row and reject duplicate routing singletons.

#### Scenario: Preserve repeated and grouped rows (handoff sip-header-fields 5–6)

- **WHEN** a caller parses a repeated singleton or a grouped routing field containing quoted commas
- **THEN** the structural result SHALL retain its ordered typed values
- **AND** the wire writer SHALL reject a repeated singleton and otherwise emit the grouped entries in order

### Requirement: Typed address fields

From, To and ordinary Contact SHALL accept both address forms. Route and Record-Route SHALL require name-address. The parser SHALL expose the URI, raw display spelling and ordered field parameters, including an optional case-preserving From or To tag. Address output SHALL enclose the URI, quote a supplied display name and place field parameters after the closing bracket.

#### Scenario: Parse and write separate URI and field parameters (handoff sip-header-fields 7–10, 16)

- **WHEN** a caller parses a bare or bracketed address using an accepted field form
- **THEN** it SHALL expose the correctly scoped URI and parameters
- **AND** the typed writer SHALL respect the field's SIP URI context and reject an incomplete address

### Requirement: Contact wildcard and numeric metadata

A Contact field SHALL represent a solitary wildcard or ordinary addresses. A wildcard SHALL carry no URI or field parameters. An explicit preference SHALL be represented in thousandths between zero and one and encoded as decimal. Contact SHALL distinguish absent preference or expiry from an explicit zero and expose expiry in seconds.

#### Scenario: Observe absence, zero and nonzero Contact metadata (handoff sip-header-fields 11–15)

- **WHEN** the caller parses and writes wildcard and ordinary Contact fields
- **THEN** wildcard output SHALL be a solitary asterisk
- **AND** numeric fields SHALL retain their presence and value, including a preference of five thousandths and zero expiry

### Requirement: Typed Via hops

Via SHALL expose a case-preserving transport token and sent-by host and optional port for SIP/2.0. It SHALL expose branch, TTL, maddr, received, response port state and extensions. The writer SHALL uppercase the transport, bracket IPv6 sent-by and maddr and write a bare IPv6 received literal. An explicit rport SHALL be positive and no greater than 65535.

#### Scenario: Round trip a hop with typed parameters (handoff sip-header-fields 17–20)

- **WHEN** a caller parses and writes a Via with an extension transport and typed parameters
- **THEN** the typed and encoded forms SHALL retain the protocol values
- **AND** invalid protocol, host, TTL, port and response port syntax SHALL fail

### Requirement: Typed Call-ID and CSeq

Call-ID SHALL preserve one case-sensitive identifier with an optional qualified word. CSeq SHALL expose its unsigned decimal number through 2147483647 and the case-sensitive SIP method. Leading zeroes in CSeq input SHALL have no effect on its numeric value.

#### Scenario: Parse and serialize transaction identity fields (handoff sip-header-fields 21–22)

- **WHEN** the caller parses a valid Call-ID and bounded CSeq using a built-in or extension method
- **THEN** the identifier and method spellings and numeric sequence SHALL remain observable
- **AND** an empty, malformed or out-of-range value SHALL fail

### Requirement: Routing field output bounds and deep copy

Standalone typed field writing SHALL return the counted name and value including their separator and excluding terminal CRLF. A short destination SHALL return an error. Contact cloning SHALL independently preserve all nested URI, display and field parameters.

#### Scenario: Write and retain a detached typed value (handoff sip-header-fields 23–24)

- **WHEN** a caller clones a Contact, reuses its source and writes a typed field
- **THEN** the clone SHALL retain its address and metadata
- **AND** the writer SHALL report a short destination and return the correct count when space is sufficient

### Requirement: Typed field name dispatch and output profiles

Typed supported field names and compact aliases SHALL dispatch under ASCII case folding to the same type and canonical primary name. A local output profile SHALL select canonical or compact names for typed fields and generated entity fields. Input recognition SHALL be independent of that output profile.

#### Scenario: Write the selected names (handoff sip-header-fields 1–2)

- **WHEN** a caller parses a mixed-case canonical or compact supported field and selects each output profile
- **THEN** the typed identity SHALL be the same and output SHALL use the chosen name
- **AND** generated Content-Length SHALL support both profiles

### Requirement: Singleton and parameter wire validation

Wire output SHALL reject duplicate singleton fields across their recognized spellings and SHALL reject repeated parameter names in typed fields under ASCII case folding. Structural parsing SHALL retain individually valid repeated rows and ordered repeated media parameters.

#### Scenario: Retain structural data and reject invalid emission (handoff sip-header-fields 3–4)

- **WHEN** callers parse repeated singleton rows or repeated media parameter names
- **THEN** the parser SHALL retain the ordered values
- **AND** the wire writer SHALL reject the duplicates

### Requirement: Ordered typed capability lists

Accept, Allow, Require, Supported and Unsupported SHALL retain ordered entries and spelling through the baseline 32-entry profile. Structural parsing SHALL retain the first 32 entries if more are supplied. A quoted comma SHALL be data. Accept, Allow and Supported SHALL support explicit empty rows, and Require and Unsupported SHALL require at least one entry on the wire.

#### Scenario: Preserve list contents and presence (handoff sip-header-fields 25–27)

- **WHEN** a caller parses a list with mixed spelling, repeated entries, quoted commas, a surplus entry or an allowed empty value
- **THEN** the result SHALL expose the retained ordered entries and distinguish an empty row from a missing row
- **AND** the writer SHALL join retained entries with comma and space

### Requirement: Typed hop count and interval fields

Max-Forwards SHALL accept unsigned decimal values through 255. Expires and Min-Expires SHALL accept unsigned decimal values through 4294967295 as distinct kinds. Retry-After SHALL expose a nonnegative delay, optional ordinary parenthesized comment and ordered parameters. Writing SHALL express counts as decimal digits.

#### Scenario: Parse and write counts and comments (handoff sip-header-fields 28–30)

- **WHEN** callers parse valid zero or boundary values and a Retry-After with a comment and parameters
- **THEN** the typed values and counted writing SHALL preserve the numeric meaning and comment and parameter order
- **AND** malformed and overflowing numeric values SHALL fail

### Requirement: Typed entity metadata

Content-Length SHALL expose a nonnegative decimal count and write decimal digits without leading zeroes when writing the typed field. Content-Type SHALL expose a single type and subtype with ordered parameters, including duplicate names in structural results. Wire-valid media SHALL write semicolon-delimited token or quoted values.

#### Scenario: Read and normalize entity fields (handoff sip-header-fields 31–32)

- **WHEN** a caller parses compact and canonical fields with optional separator whitespace and quoted media parameters
- **THEN** counts and parameter meaning SHALL remain observable and standalone writing SHALL normalize separators
- **AND** malformed numeric or media values SHALL fail

### Requirement: Media comparison and independent copies

Media comparisons SHALL support type and subtype alone, shared parameters, and all parameters. Type, subtype and parameter names SHALL fold ASCII case. Parameter order SHALL have no effect and tested value spellings SHALL remain significant. Deep copies SHALL retain independent typed list and media storage.

#### Scenario: Compare equivalent orderings and detach a copy (handoff sip-header-fields 33–34)

- **WHEN** a caller compares reordered or partially overlapping parameter sets using each supported mode
- **THEN** the comparison SHALL apply the selected mode and preserve value distinctions
- **AND** an independently copied media or list field SHALL remain usable after input reuse

### Requirement: Frozen custom header parser registration

A configured parser SHALL freeze registrations for unique SIP header names and optional aliases. Registered names SHALL match under ASCII folding in standalone value, header list and full message parsing. The callback SHALL receive a borrowed counted field value and report a complete consumed extent and its resulting header. Parser-local registrations SHALL retain the encountered wire spelling and remain isolated between endpoints.

#### Scenario: Resolve a custom field and alias (handoff sip-header-fields 35–36, 38)

- **WHEN** a configured endpoint parser receives a registered full name or alias using any supported entry point
- **THEN** it SHALL invoke that registration and expose the returned header value
- **AND** a separate endpoint without that registration SHALL retain ordinary generic behavior

### Requirement: Recover from custom field syntax errors

A custom parser failure or incomplete consumption SHALL reject the field without generic fallback. Standalone value parsing SHALL report the failure directly. Default header list and whole-message parsing SHALL retain valid surrounding rows and report encountered names in enabled diagnostics. Header list stop-on-error SHALL return the valid prefix.

#### Scenario: Reject one registered field (handoff sip-header-fields 37)

- **WHEN** a custom parser rejects a field between two valid rows
- **THEN** default recovery SHALL preserve those valid rows in order and expose the rejected field's diagnostic
- **AND** stop-on-error list parsing SHALL return only the previous valid rows
