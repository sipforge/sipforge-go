## ADDED Requirements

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
