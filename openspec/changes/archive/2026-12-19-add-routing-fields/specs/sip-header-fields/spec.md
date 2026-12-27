## ADDED Requirements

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
