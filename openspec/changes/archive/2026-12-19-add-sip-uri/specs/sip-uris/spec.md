## Purpose

Represent SIP and SIPS URIs with counted input, explicit components and operation-specific rendering and comparison.

## ADDED Requirements

### Requirement: Counted SIP URI input

Standalone parsing SHALL read exactly the supplied bytes, preserve the input, recognize SIP and SIPS without ASCII case sensitivity and return no partial URI on syntax failure. A parsed result MAY borrow stable input. A clone SHALL preserve all component values independently of source storage.

#### Scenario: Parse with an adjacent range and clone (handoff sip-uris 1–3, 16)

- **WHEN** a caller parses a counted SIP or SIPS input with user information, a host and an optional port, immediately followed by unrelated storage
- **THEN** only the supplied range SHALL be parsed and the host spelling SHALL remain available
- **AND** malformed input SHALL leave earlier successful parses and source bytes intact
- **AND** an independent clone SHALL survive overwriting the original source

### Requirement: Escaped URI components and numeric presence

SIP URI parsing SHALL decode valid component escapes exactly once, preserve literal plus signs and recognize known parameter names after decoding and ASCII folding. It SHALL preserve ordered extension parameters and URI headers, including bare extensions and empty header values. Port and TTL SHALL be range checked. TTL absence SHALL be distinguishable from zero.

#### Scenario: Address with escaped and literal separators (handoff sip-uris 4–5, 17–18)

- **WHEN** a caller parses escaped separators in user, password, parameters and headers
- **THEN** escaped bytes SHALL be exposed once, and literal grammar delimiters SHALL retain their syntactic meaning
- **AND** port zero SHALL have the specified utility representation and a present zero TTL SHALL remain present
- **AND** a bare From or To parse SHALL reject trailing URI parameters or headers

### Requirement: Counted URI rendering contexts

URI utility rendering SHALL select the components permitted by its operation context and use a local From or To port setting, as described in the handoff. A sufficient destination SHALL receive only the counted output, and a short destination SHALL produce a capacity error. Protocol rendering SHALL use field-specific syntax, emit the equals delimiter for an allowed empty URI header value and enforce transport and TTL restrictions.

#### Scenario: Utility and protocol context outputs (handoff sip-uris 6–10, 21)

- **WHEN** a populated URI is rendered in each available context
- **THEN** the utility SHALL use the specified context-specific component choices
- **AND** protocol use SHALL distinguish registration or redirection Contact from dialog Contact
- **AND** SIPS SHALL require reliable transport for protocol use and TTL SHALL require UDP with a multicast maddr
- **AND** exact storage SHALL suffice without an extra byte

### Requirement: URI matching and independent values

Matching SHALL preserve SIP versus SIPS, case-sensitive user information and ASCII-insensitive host names. Protocol comparison of IP literals SHALL use binary identity. URI headers SHALL match in any comparison context according to their field rules without regard to order. Utility comparison SHALL select known fields by context, compare shared extensions by the approved rules and ignore the loose-routing flag.

#### Scenario: Context comparison and independent construction (handoff sip-uris 11–13, 19–20, 22–24)

- **WHEN** callers compare equivalent address spellings and exercise independent values concurrently
- **THEN** context rules SHALL determine which explicit field differences prevent a match
- **AND** constructing, selecting either scheme or copying independently SHALL preserve the requested scheme and address components
