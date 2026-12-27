## ADDED Requirements

### Requirement: Counted scanner session

A scanner SHALL operate within a supplied byte slice and report EOF at the end of that slice. Span results SHALL borrow the supplied bytes, include interior and final zeros, and expose capacity equal to their length.

#### Scenario: Scan an exact input with a neighboring range (handoff text-utilities 15)

- **WHEN** a caller reads a range containing a final zero immediately before another range in shared storage
- **THEN** the result SHALL include the zero, refer to the original counted extent and report EOF
- **AND** an empty scanner SHALL report EOF at initialization

### Requirement: Scanner byte sets

Byte sets SHALL support membership, construction from literal bytes, half-open ranges, ASCII letters and ASCII digits, and individual and range edits. Union and inversion SHALL cover the full byte domain. Copies SHALL have independent membership.

#### Scenario: Independent membership edits (handoff text-utilities 16)

- **WHEN** a caller duplicates a set, removes a byte, or inverts the union of two sets
- **THEN** the duplicate's edit SHALL leave the original intact, upper range bounds SHALL remain exclusive, and the inverted union SHALL complement both inputs

### Requirement: Scanner prefix and delimiter boundaries

Lookahead SHALL return the longest prefix satisfying the membership or delimiter predicate, plus the following byte or zero at the end, and SHALL leave the cursor in place. Membership consumption SHALL require at least one member. Delimiter consumption SHALL accept a set, byte or list of bytes, leave a found delimiter available in disabled skip mode, and return the remainder for an absent delimiter.

#### Scenario: Inspect and consume before a punctuation byte (handoff text-utilities 17, 18, 20)

- **WHEN** a caller looks ahead and consumes at or before a delimiter
- **THEN** lookahead SHALL leave the cursor intact, and consumption SHALL advance only across the counted prefix when auto-skipping is disabled
- **AND** a delimiter at the current cursor SHALL produce an empty prefix
- **AND** an unmatched initial byte SHALL fail a membership read

### Requirement: Scanner fixed and quoted reads

Single-byte and fixed-length reads SHALL return their counted input and move the cursor past it. Fixed-count advancement SHALL let the caller request the configured skipping step. Quoted reads SHALL consume and return both matching delimiters and the enclosed bytes for the selected pair.

#### Scenario: Fixed advancement and matching quote pairs (handoff text-utilities 19, 21)

- **WHEN** a caller advances without opting into automatic skipping
- **THEN** whitespace immediately after the advanced range SHALL remain available
- **AND** a later quoted read SHALL return the complete span using the closing byte for its opening byte

### Requirement: Scanner whitespace and line movement

Initialization and ordinary reads SHALL apply the configured mode: disabled, horizontal space and tab, horizontal plus indented CRLF continuation, or horizontal plus any CRLF. Tokens SHALL exclude skipped whitespace. Explicit horizontal skipping SHALL work in disabled mode. Explicit newline reading SHALL consume CRLF, CR or LF as one break. Explicit line skipping SHALL reach the next line.

#### Scenario: Continue an indented header and preserve the next header (handoff text-utilities 22–23)

- **WHEN** the caller consumes tokens across an indented line and approaches an unindented line in continuation mode
- **THEN** the cursor SHALL skip the indented continuation and stop at the CRLF before the unindented line
- **AND** consuming that newline explicitly SHALL advance to the next line at column zero

### Requirement: Scanner positioned errors

Scanner lookahead and membership consumption at EOF, a membership read at a nonmember, a fixed-count read beyond the supplied slice, and a newline read at an ordinary character SHALL return errors carrying the current byte offset, one-based line and zero-based column. These failures SHALL leave the cursor unchanged.

#### Scenario: Failing reads report the unchanged cursor (handoff text-utilities 24)

- **WHEN** a caller attempts lookahead at EOF or performs a read that cannot match the remaining input
- **THEN** the error SHALL identify the position without invoking a callback or reading any neighboring bytes
