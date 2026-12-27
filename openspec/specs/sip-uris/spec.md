# sip-uris Specification

## Purpose
Represent SIP and SIPS URIs with counted input, explicit components and operation-specific rendering and comparison.

## Requirements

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

### Requirement: Common Go URI result

`sip.ParseURI` SHALL return a concrete `*sip.URI` for SIP/SIPS, TEL, opaque URI and name-address forms. The result SHALL identify its kind, expose a borrowed SIP/SIPS value where applicable, and provide context-aware matching and counted writing. Cloning SHALL create an independently owned value. A malformed stored child SHALL prevent a name-address clone while an intentionally empty wrapper SHALL remain cloneable.

#### Scenario: Use a common result across URI forms (handoff sip-uris 2, 25, 32, 35, 42)

- **WHEN** a caller parses a counted SIP/SIPS, TEL, opaque or name-address span
- **THEN** the common URI result SHALL identify the form and provide its matching and rendering behavior
- **AND** an independently cloned result SHALL retain its data after reuse of the source buffer

### Requirement: Counted telephone URI values

Telephone URI parsing SHALL recognize the scheme with ASCII case folding, retain the subscriber spelling and expose the recognized extension, ISDN subaddress and context separately from ordered extension parameters. Valid escapes SHALL decode once. Invalid number syntax, empty explicit parameter values and dangling separators SHALL fail.

#### Scenario: Preserve global and local number spelling (handoff sip-uris 25–27)

- **WHEN** callers parse global and context-qualified local numbers and a TEL URI with escaped parameter values
- **THEN** the subscriber spelling, context and extension values SHALL remain observable
- **AND** malformed numbers and parameter suffixes SHALL return no value

### Requirement: Telephone URI rendering and standard use

Utility rendering SHALL preserve extension encounter order in all operation contexts. Standard TEL output SHALL place extension or subaddress first, then context, then other parameters sorted by name. Standard use SHALL require context for local numbers, prohibit concurrent extension and subaddress and reject unknown mandatory parameters.

#### Scenario: Utility order and canonical standard emission (handoff sip-uris 14, 28)

- **WHEN** a caller renders a qualified local number with extension and ordered extension parameters
- **THEN** utility output SHALL preserve the extension encounter order after recognized components
- **AND** standard output SHALL sort the additional names and respect required escaping and mandatory-parameter policy

### Requirement: Telephone URI equality and number ordering

Telephone URI matching SHALL ignore visual separators and ASCII case in the subscriber, extension and numeric context, and retain the significance of a leading plus. Domain contexts and extension name/value sets SHALL compare with ASCII folding. ISDN subaddress comparisons SHALL ignore ASCII case and keep visual separators significant. Standalone number comparison SHALL return an ordering sign.

#### Scenario: Compare equivalent and different number forms (handoff sip-uris 29–31)

- **WHEN** callers compare equivalent numeric spellings and reorder extension parameters
- **THEN** the values SHALL match, and absent or differing parameters SHALL prevent a match
- **AND** the standalone number comparator SHALL order unequal normalized numbers

### Requirement: Opaque fallback URI values

Fallback parsing SHALL retain the scheme spelling and counted opaque content after the first colon. It SHALL reject missing delimiter, empty content and raw whitespace. Utility writing SHALL reproduce the stored text. Utility comparison SHALL fold ASCII case without normalizing escape or dot-segment spelling. Protocol writing SHALL validate the absolute URI syntax and reject raw fragments. Protocol comparison SHALL fold the scheme and compare opaque content byte for byte.

#### Scenario: Preserve a fallback URI with a fragment (handoff sip-uris 32–34)

- **WHEN** the caller parses opaque content including escapes, punctuation and a fragment
- **THEN** utility rendering SHALL preserve the original spelling
- **AND** a scheme change or a change beyond ASCII case SHALL prevent matching

### Requirement: Name-address scope and display

A bracketed URI SHALL produce exactly one wrapper with a separately accessible display and child. Force wrapping SHALL wrap a bare value with an empty display. The wrapper SHALL delegate scheme and underlying URI lookup to its child. Quoted display SHALL retain quoted-pair spelling and unquoted display SHALL trim surrounding space and tab. A malformed wrapper SHALL fail without returning a partial value.

#### Scenario: Distinguish wrapper and child scope (handoff sip-uris 35–38)

- **WHEN** a caller parses a bracketed From or To URI with child parameters or uses the force-name-address option
- **THEN** the resulting wrapper SHALL contain the full URI parameters of its enclosed child
- **AND** the standalone bare From or To profile SHALL reject parameterized TEL while preserving opaque semicolon content

### Requirement: Name-address operations and URI bounds

Request-URI rendering SHALL omit name-address wrapping. Other rendering contexts SHALL bracket the child and quote nonempty display text. Equality SHALL compare display bytes and the child in the requested context. Clone and assignment SHALL retain independent child and display values. Other URI forms SHALL write counted results with exact storage and report insufficient capacity.

#### Scenario: Compare and retain wrapped values after source reuse (handoff sip-uris 2, 39–42)

- **WHEN** a caller clones or assigns a wrapped URI, overwrites the original source and renders the result
- **THEN** it SHALL preserve the child and display and use the selected context's wrapper rule
- **AND** matching SHALL distinguish display differences and compare wrappers separately from bare values
- **AND** exact storage SHALL suffice without a sentinel

### Requirement: Enclosing address field scope

An enclosing address field that offers both address forms SHALL require angle brackets for an embedded URI with a literal comma, semicolon or question mark. URI parameters inside brackets SHALL remain part of the URI. Parameters after a bare address or after closing brackets SHALL be field parameters.

#### Scenario: Distinguish URI and field parameters (handoff sip-uris 15)

- **WHEN** a caller parses a bracketed URI with URI parameters and enclosing field parameters, or a bare address with a field parameter
- **THEN** the parser SHALL retain the distinct parameter scopes
- **AND** the writer SHALL emit the URI parameters inside brackets and the field parameters after them

### Requirement: Registry names in URI header equality

URI header matching SHALL use the supported built-in alias registry before field value comparison. Known compact and canonical spellings SHALL address the same field. Unknown names SHALL continue to compare with ASCII case folding. Values SHALL retain the comparison rule for the resolved field.

#### Scenario: Compare compact and canonical URI header names

- **WHEN** otherwise equal URIs carry a supported header under its compact spelling and canonical spelling
- **THEN** the names SHALL compare as the same field under the selected equality context
