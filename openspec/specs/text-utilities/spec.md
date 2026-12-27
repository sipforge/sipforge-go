# text-utilities Specification

## Purpose
Define byte-level operations for bounded parsing and writing with explicit ownership.

## Requirements

### Requirement: Counted byte storage

Counted ranges SHALL expose exactly the supplied bytes, including embedded and final zero bytes. Assignment of a borrowed range SHALL share the backing data. An owned duplicate SHALL keep an independent copy. A bounded copy SHALL return the longest prefix that fits, preserve untouched bytes and perform zero writes for a zero-length destination.

#### Scenario: Exact input and adjacent storage (handoff text-utilities 5–7)

- **WHEN** a caller compares, assigns, duplicates or copies a counted range with a guard or a second range adjacent to it
- **THEN** only the counted bytes SHALL participate and the adjacent bytes SHALL remain intact
- **AND** mutations of the original SHALL be observable through an assigned borrow and absent from the duplicate
- **AND** copying SHALL report the count of transferred bytes and write no sentinel

### Requirement: Bounded percent encoding

An encoder SHALL copy allowed bytes as-is and write other bytes as a percent sign and two hex digits. It SHALL return the encoded byte count when the result fits and a short-buffer error when it does not fit.

#### Scenario: Percent encoding and capacity (handoff text-utilities 1–2)

- **WHEN** a caller encodes text containing a space and a percent sign with a set containing only ASCII letters
- **THEN** both bytes SHALL be escaped and their full encoded lengths counted
- **AND** adding space to the set SHALL preserve the literal space
- **AND** an exact-length destination SHALL suffice, a short destination SHALL remain intact on error, and empty input SHALL succeed in an empty destination

### Requirement: Single-pass percent decoding and ownership

Decoding SHALL accept hex digits in either case, emit each escaped octet once and preserve literal bytes, including plus signs, malformed escape spellings and incomplete triplets. The convenience decoder SHALL return independent bytes after transforming an escape and MAY borrow if nothing was transformed. The destination decoder SHALL write only counted bytes in caller storage.

#### Scenario: Decoding into separate storage (handoff text-utilities 3–4)

- **WHEN** a caller decodes mixed-case escapes, a nested percent spelling, a malformed pair and a literal plus
- **THEN** the decoder SHALL produce a single decoding pass, preserving bytes without valid escapes
- **AND** a valid escape round trip SHALL preserve an original literal percent
- **AND** the caller destination SHALL preserve its unused suffix
- **AND** overwriting the input SHALL leave a transformed convenience result unchanged

### Requirement: ASCII comparison and trimming

Byte comparison SHALL preserve lexicographic ordering over the entire range or the supplied prefixes. Case-folded comparison SHALL fold ASCII letters only. Trimming SHALL borrow the surviving range after removing the selected leading and trailing ASCII whitespace, including space, tab, LF, VT, FF and CR.

#### Scenario: Prefix ends and borrowed trim (handoff text-utilities 8–9)

- **WHEN** counted ranges are compared with different length limits, letter case or non-ASCII bytes, or trimmed at either end
- **THEN** ordering SHALL respect byte positions, ASCII folding and the shorter extent after an equal prefix
- **AND** trimming SHALL preserve interior whitespace and source bytes, and return an empty range for empty or all-whitespace input when trimming both ends

### Requirement: Checked decimal prefixes

Decimal conversion SHALL skip leading ASCII space or tab and consume the initial digit run with an optional sign for signed results. It SHALL report syntax failure with no consumed bytes when there are no digits, including when a sign is supplied for an unsigned result. It SHALL return the consumed count and clamp a range error to the corresponding signed or unsigned limit.

#### Scenario: Decimal syntax, suffix and limits (handoff text-utilities 10–13)

- **WHEN** the caller submits signed prefixes, zero, invalid inputs or boundary spellings
- **THEN** suffixes SHALL remain unconsumed and ordinary zero SHALL be distinguishable from invalid input
- **AND** exact bounds SHALL succeed and out-of-range values SHALL report the corresponding saturated limit and a range error

### Requirement: Counted decimal formatting

Unsigned decimal formatting SHALL write unpadded digits to caller storage when sufficient capacity is provided and expose their count. A successful write SHALL preserve the unused suffix.

#### Scenario: Exact storage for zero (handoff text-utilities 14)

- **WHEN** a caller formats zero with one available destination byte
- **THEN** the sole output byte SHALL be the digit zero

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
