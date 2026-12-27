## ADDED Requirements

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
