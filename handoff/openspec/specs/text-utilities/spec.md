# text-utilities Specification

## Purpose

Define shared operations for counted byte sequences, stateful token scanning, and percent-escaped component values.

## Requirements

### Requirement: Percent escaping by allowed byte set

The percent encoder SHALL copy bytes in the caller's allowed set in input order and replace every other byte with a percent sign followed by two hexadecimal digits representing that byte, as defined in RFC 3986 §2.1. The output SHALL be a counted byte sequence.

#### Scenario: Escape a space and a percent sign

- **GIVEN** input `a %` and an allowed set containing only ASCII letters
- **WHEN** the caller encodes the input with sufficient capacity
- **THEN** the output SHALL be `a%20%25` and its length SHALL be 7

#### Scenario: Retain an allowed space

- **GIVEN** input `a %`, an allowed set containing ASCII letters and space, and sufficient capacity
- **WHEN** the caller encodes the input
- **THEN** the output SHALL be `a %25` and its length SHALL be 5

### Requirement: Bounded percent encoding

The encoder SHALL report success and the encoded byte length when the entire result fits within the declared destination capacity. The encoder SHALL report insufficient capacity when the entire result does not fit.

#### Scenario: Exact capacity

- **WHEN** the caller encodes one space excluded from the allowed set with capacity 3
- **THEN** encoding SHALL succeed with the three bytes `%20`

#### Scenario: Capacity one byte too small

- **WHEN** the caller encodes one space excluded from the allowed set with capacity 2
- **THEN** the encoder SHALL report insufficient capacity

#### Scenario: Empty input at zero capacity

- **WHEN** the caller encodes an empty sequence with destination capacity zero
- **THEN** encoding SHALL succeed with output length zero

### Requirement: Single-pass percent decoding

For input whose percent signs are part of valid hexadecimal escapes, the decoder SHALL replace each escape with its octet and accept either hex case, per RFC 3986 §2.1. Other literal bytes SHALL pass through. Its length SHALL count output bytes. Decoded bytes SHALL be emitted without further decoding. Both forms SHALL return the tested literal `a%QZb` unchanged without a separate syntax-validation status.

#### Scenario: Hexadecimal case and literal plus

- **WHEN** the caller decodes `%4A%4a%4b+`
- **THEN** the output SHALL be the four bytes `JJK+`

#### Scenario: Nested percent spelling

- **WHEN** the caller decodes `%2520`
- **THEN** the output SHALL be the three bytes `%20`

#### Scenario: Benign literal with a nonhexadecimal pair

- **WHEN** the caller decodes `a%QZb` using either decoding form
- **THEN** the returned sequence SHALL be the five input bytes, with no separate syntax-validation status

#### Scenario: Round trip with a literal percent sign

- **GIVEN** the bytes `a %` and an allowed set containing only ASCII letters
- **WHEN** the caller encodes the bytes and decodes that result once
- **THEN** the decoded sequence SHALL equal the three original bytes

### Requirement: Percent decoder result lifetime

The caller-destination decoder SHALL return the result in supplied writable storage and SHALL support a destination sized to the input length. The allocator-taking decoder SHALL return independently allocated result bytes when it decodes a valid escape and MAY return a borrowed input range when the input contains no percent sign. A borrowed result SHALL remain valid while its backing input remains available and an allocated result while its allocation remains available.

#### Scenario: Caller storage sized to the input

- **GIVEN** input `a%20b` and 5 writable destination bytes
- **WHEN** the caller decodes into the destination
- **THEN** its first three bytes SHALL be `a b` and the returned length SHALL be 3

#### Scenario: Allocator-backed decoded result

- **GIVEN** mutable input `a%20b` and an allocator whose allocation remains live
- **WHEN** the caller decodes with the allocator and then changes the first input byte
- **THEN** the returned bytes SHALL still be `a b`

#### Scenario: Allocator-taking decoder with no escapes

- **WHEN** the caller uses the allocator-taking decoder on `a+b` and keeps the input available
- **THEN** the returned bytes SHALL be `a+b` and the length SHALL be 3

### Requirement: Counted byte views

A counted text view SHALL expose only the bytes within its declared length, including any interior zero bytes. A view of length zero SHALL represent empty text. Assigning a borrowed view SHALL produce a view of the same backing bytes, valid while those bytes remain available.

#### Scenario: Declared length ends inside backing storage

- **GIVEN** backing bytes `abcXYZ` and a view with length 3
- **WHEN** the caller compares the view with the counted bytes `abc`
- **THEN** the comparison SHALL report equality

#### Scenario: Assigned view shares storage

- **GIVEN** a borrowed view of the mutable bytes `abc`
- **WHEN** the caller assigns the view to another value and changes the middle backing byte to `X`
- **THEN** both views SHALL expose `aXc`

### Requirement: Independent counted duplication

The duplicator SHALL copy the counted bytes into independent storage. Its terminated form SHALL also provide a trailing zero beyond the reported text length. The result SHALL be valid for the lifetime of the destination allocation.

#### Scenario: Duplicate without retaining the source

- **GIVEN** a mutable source containing `abc`
- **WHEN** the caller duplicates it in terminated form and changes the source to `xbc`
- **THEN** the duplicate SHALL contain `abc` with reported length 3 and a zero byte immediately after the text

### Requirement: Bounded counted copying

With separate readable source and writable destination and a positive declared limit, bounded copying SHALL transfer the longest source prefix that fits. The terminated form SHALL reserve one byte within the limit for a trailing zero. Both forms SHALL report the count of transferred text bytes and preserve bytes at or beyond the declared limit.

#### Scenario: Plain copy truncates at capacity

- **GIVEN** source `abcd` and a destination containing `XXXX`
- **WHEN** the caller copies with a limit of 2 in plain form
- **THEN** the destination SHALL contain `abXX` and the reported count SHALL be 2

#### Scenario: Terminated copy reserves capacity

- **GIVEN** source `abcd` and a destination containing `XXXX`
- **WHEN** the caller copies with a limit of 3 in terminated form
- **THEN** the destination SHALL contain bytes `a b 00 X` and the reported count SHALL be 2

#### Scenario: Capacity for a terminator alone

- **WHEN** the caller copies a nonempty source in terminated form with a limit of 1
- **THEN** the destination SHALL begin with a zero byte and the reported count SHALL be zero

### Requirement: ASCII lexicographic comparison

ASCII text comparison SHALL report the sign of lexicographic ordering. The case-insensitive form SHALL compare ASCII letters without regard to case. A bounded comparison SHALL compare at most the requested prefix length, with an operand ending earlier sorting first after an equal prefix. Where the interface accepts terminated text, that operand SHALL end at its first zero byte.

#### Scenario: Case-sensitive and case-insensitive results

- **WHEN** the caller compares `Ab` with `ab` using each comparison form
- **THEN** the case-sensitive result SHALL be negative and the case-insensitive result SHALL be zero

#### Scenario: A bounded comparison reaches the end of one operand

- **WHEN** the caller compares `a` with `ab` with limits of 0, 1, and 2 in separate calls
- **THEN** the first two results SHALL be zero and the third result SHALL be negative

### Requirement: Trimming ASCII whitespace

The trimmer SHALL remove contiguous ASCII space, horizontal tab, line feed, vertical tab, form feed, and carriage return at the selected leading end, trailing end, or both ends. The returned range SHALL borrow the original storage and the source bytes SHALL remain intact.

#### Scenario: Trim both ends while retaining interior space

- **WHEN** the caller trims both ends of `\t a b\r\n`
- **THEN** the result SHALL expose the three original bytes `a b` and the source SHALL retain all of its bytes

#### Scenario: Trim an all-whitespace or empty span

- **WHEN** the caller trims both ends of either a span of ASCII whitespace alone or an empty span
- **THEN** the result SHALL have length zero

### Requirement: Checked decimal prefix conversion

Checked signed and unsigned base-10 conversion SHALL use the counted input, skip leading ASCII space or horizontal tab, and convert the initial decimal digit run, permitting an unconsumed suffix. Signed conversion SHALL accept a single preceding plus or minus sign. Unsigned conversion SHALL reject a preceding sign.

#### Scenario: Signed prefix with whitespace and leading zeroes

- **WHEN** the caller converts ` \t-007kg` in signed form
- **THEN** conversion SHALL succeed with value −7

#### Scenario: Positive sign in signed and unsigned forms

- **WHEN** the caller converts `+5` in each form
- **THEN** the signed operation SHALL succeed with value 5 and the unsigned operation SHALL report invalid input

### Requirement: Checked decimal syntax failure

Checked decimal conversion SHALL report invalid input and preserve the previous numeric output when given an empty span or an ordinary word with no leading decimal digit run.

#### Scenario: Empty or nonnumeric input

- **GIVEN** the numeric output is initialized to 42
- **WHEN** the caller converts an empty span or `word` in either checked form
- **THEN** conversion SHALL report invalid input and the output SHALL remain 42

### Requirement: Checked decimal range handling

Checked decimal conversion SHALL accept representable boundary values. A value above the result type's maximum SHALL report an upper-range error and set the output to that maximum. A signed value below its minimum SHALL report a lower-range error and set the output to that minimum.

#### Scenario: Boundary values convert successfully

- **WHEN** the caller converts the decimal spelling of the signed minimum, signed maximum, or unsigned maximum in the corresponding form
- **THEN** conversion SHALL succeed with that exact boundary value

#### Scenario: Out-of-range values are clamped

- **WHEN** the caller converts the decimal spelling of one above the signed or unsigned maximum, or one below the signed minimum, in the corresponding form
- **THEN** a value above the maximum SHALL report an upper-range error and store the maximum
- **AND** a signed value below the minimum SHALL report a lower-range error and store the minimum

### Requirement: Basic unsigned decimal zero result

The unchecked unsigned decimal conversion SHALL return zero for an initial digit run with value zero and for an input that consumes no digits.

#### Scenario: Digit zero and no digits

- **WHEN** the caller converts `0` and `word` separately in the unchecked form
- **THEN** each result SHALL be zero

### Requirement: Unpadded unsigned decimal formatting

With sufficient writable destination storage, unpadded unsigned decimal formatting SHALL write the value's decimal digits followed by a zero byte and report the digit count.

#### Scenario: Format zero

- **WHEN** the caller formats the unsigned value zero
- **THEN** the destination SHALL begin with the digit `0` followed by a zero byte and the reported count SHALL be 1

### Requirement: Counted scanner session

A scanner SHALL operate on the caller's declared byte range and report EOF when its cursor reaches the range end. Interfaces that require terminated input SHALL take a zero byte at the declared end, outside the count. Scan results SHALL borrow the input bytes. The caller SHALL keep the backing input available for the session and for use of any returned views, and use the scanner cursor sequentially.

#### Scenario: Empty scanner input

- **GIVEN** a valid scanner input with byte count zero
- **WHEN** the caller initializes the scanner and queries EOF
- **THEN** the scanner SHALL report EOF

#### Scenario: Scan result borrows input

- **GIVEN** a scanner on mutable input `abc`, with automatic skipping disabled
- **WHEN** the caller reads three bytes and then changes the second input byte
- **THEN** the returned view SHALL reflect the changed byte and the scanner SHALL report EOF

### Requirement: Scanner byte sets

Scanner byte sets SHALL support boolean membership and construction from literals, half-open byte ranges, ASCII letters, and ASCII digits. Literal and range edits SHALL add or remove membership as requested. Union SHALL include bytes in either operand, and inversion SHALL reverse membership. A duplicate SHALL start with the source membership and support independent edits.

#### Scenario: Range boundary and independent edit

- **GIVEN** a set containing only the half-open range from `a` to `d`
- **WHEN** the caller duplicates the set and removes `b` from the duplicate
- **THEN** the original SHALL contain `b` and the duplicate SHALL exclude it
- **AND** both sets SHALL contain `c` and exclude `d`

#### Scenario: Union followed by inversion

- **GIVEN** a set of ASCII digits and a set of ASCII letters
- **WHEN** the caller forms their union and then inverts its membership
- **THEN** the resulting set SHALL exclude `3` and `Z` and contain `@`

### Requirement: Scanner membership lookahead

On nonempty remaining input, membership lookahead SHALL return the longest prefix consisting of bytes in the selected set, possibly empty, and SHALL leave the cursor in place. Its following-byte result SHALL identify the next byte or zero at the declared end.

#### Scenario: Prefix ends at a nonmember

- **GIVEN** the scanner is positioned at `ab1` and the set contains ASCII letters
- **WHEN** the caller looks ahead by membership
- **THEN** the view SHALL be `ab`, the following byte SHALL be `1`, and the cursor SHALL still be at `a`

#### Scenario: First byte is a nonmember

- **GIVEN** the scanner is positioned at `1a` and the set contains ASCII letters
- **WHEN** the caller looks ahead by membership
- **THEN** the view SHALL be empty, the following byte SHALL be `1`, and the cursor SHALL still be at `1`

### Requirement: Scanner membership consumption

Membership consumption SHALL require a matching first byte and return the longest prefix consisting of bytes in the selected set. It SHALL consume that prefix before applying configured automatic whitespace skipping.

#### Scenario: Member run followed by punctuation

- **GIVEN** the scanner is positioned at `ab,cd` with automatic skipping disabled
- **WHEN** the caller consumes a run of ASCII letters
- **THEN** the returned view SHALL be `ab` and the cursor SHALL be at the comma

### Requirement: Scanner fixed-count operations

Single-byte and fixed-count consumption SHALL return the requested input and advance past it. Fixed-count advancement SHALL move across the requested bytes and let the caller choose whether to apply configured whitespace skipping.

#### Scenario: Consume one byte and then a fixed span

- **GIVEN** a scanner at `:a b,` with automatic skipping disabled
- **WHEN** the caller consumes one byte, then consumes exactly three bytes
- **THEN** the first result SHALL be the colon and the next result SHALL be `a b`
- **AND** the scanner SHALL now be at the comma

#### Scenario: Choose whether to skip after advancing

- **GIVEN** two scanners positioned at `a b` in horizontal whitespace mode
- **WHEN** the caller advances each by one byte and requests automatic skipping only for the second
- **THEN** the first cursor SHALL be at the space and the second SHALL be at `b`

### Requirement: Scanner delimiter boundaries

Delimiter lookahead SHALL return the prefix before the first byte in the delimiter set, preserve the cursor, and report the delimiter byte or zero at the declared end. With automatic skipping disabled, consumption using a delimiter set, byte, or byte list SHALL similarly return the prefix and leave any delimiter available. An immediate delimiter SHALL yield an empty prefix and an absent delimiter SHALL allow the entire remaining input to be returned.

#### Scenario: Delimiter remains available

- **GIVEN** the scanner is positioned at `alpha,beta` with automatic skipping disabled
- **WHEN** the caller looks ahead with comma as the delimiter and then consumes to it
- **THEN** both views SHALL be `alpha`, the lookahead SHALL report the comma, and the cursor after consumption SHALL be at the comma

#### Scenario: Immediate and absent delimiters

- **WHEN** the caller consumes to a comma in `,beta` and `beta` in separate scanner sessions with automatic skipping disabled
- **THEN** the first result SHALL be empty with the cursor at the comma
- **AND** the second result SHALL be `beta` with the cursor at EOF

### Requirement: Scanner quoted spans

For ordinary input enclosed by a supplied quote pair, quoted consumption SHALL return a view containing the opening and closing bytes and the enclosed bytes. A read configured with multiple quote pairs SHALL recognize the closing byte for the selected opening byte.

#### Scenario: Read a matched quoted span

- **GIVEN** a scanner positioned at `"a b",` with automatic skipping disabled
- **WHEN** the caller consumes a quoted span with double quotes as a configured pair
- **THEN** the returned view SHALL be `"a b"` and the cursor SHALL be at the comma

### Requirement: Scanner whitespace skipping

The scanner SHALL apply its configured whitespace mode at initialization and after ordinary token reads. Disabled mode SHALL preserve whitespace. Horizontal mode SHALL skip spaces and tabs up to CRLF. Header-continuation mode SHALL also skip CRLF and its following indentation when the next line starts with space or tab, and stop at CRLF before an unindented line. Newline mode SHALL skip both kinds of CRLF. Token views SHALL exclude bytes traversed only by automatic skipping.

#### Scenario: Initialization with horizontal mode enabled or disabled

- **GIVEN** input beginning with space, horizontal tab, and `a`
- **WHEN** the caller initializes separate scanners with horizontal mode enabled and with automatic skipping disabled
- **THEN** the enabled scanner SHALL be at `a` and the disabled scanner SHALL be at the space

#### Scenario: Header continuation and line boundary

- **GIVEN** header-continuation mode and input `a\r\n\tb\r\nc`
- **WHEN** the caller consumes a run of ASCII letters twice
- **THEN** the first result SHALL be `a` and the cursor after the first read SHALL be at `b`
- **AND** the second result SHALL be `b` and the cursor after the second read SHALL be at the second CRLF

#### Scenario: Horizontal and newline modes at CRLF

- **GIVEN** input `a\r\nb`
- **WHEN** the caller consumes a run of ASCII letters in separate scanners configured for horizontal and newline modes
- **THEN** each result SHALL be `a`
- **AND** the horizontal-mode cursor SHALL be at the CRLF and the newline-mode cursor SHALL be at `b`

#### Scenario: Explicitly skip horizontal whitespace

- **GIVEN** a scanner positioned at space and horizontal tab followed by `a`, with automatic skipping disabled
- **WHEN** the caller explicitly skips horizontal whitespace
- **THEN** the cursor SHALL be at `a`

### Requirement: Scanner explicit line movement

An explicit newline read SHALL treat CRLF, standalone CR, and standalone LF each as one line break. With automatic skipping disabled, this operation SHALL advance the one-based line number by one and the next line SHALL start at column zero. Explicitly skipping the rest of a CRLF-terminated line SHALL place the cursor at the next line.

#### Scenario: Recognize each newline spelling

- **GIVEN** separate scanners at the start of line 1 whose inputs begin with CRLF, standalone CR, or standalone LF followed by `a`, with automatic skipping disabled
- **WHEN** the caller explicitly reads a newline on each scanner
- **THEN** each cursor SHALL be at `a` on line 2 at column zero

#### Scenario: Skip a complete line

- **GIVEN** a scanner positioned at the start of `first\r\nsecond`, with automatic skipping disabled
- **WHEN** the caller skips the current line
- **THEN** the cursor SHALL be at the start of `second`

### Requirement: Scanner syntax-error notification

The scanner SHALL invoke the supplied syntax-error callback synchronously with the current scanner instance for membership or delimiter lookahead at EOF, membership consumption at EOF or at a nonmember, fixed-count consumption beyond the remaining bytes, or an explicit newline read at an ordinary character.

#### Scenario: Lookahead and membership consumption at EOF

- **GIVEN** three separate scanners each at EOF, each with a callback that records its scanner and exits the operation
- **WHEN** the caller attempts membership lookahead, delimiter lookahead, and membership consumption on the respective scanners
- **THEN** the callback SHALL run for each attempt with that scanner at EOF

#### Scenario: Operation fails at the current cursor

- **GIVEN** separate scanners with exactly one byte `a` remaining and a callback that records the scanner's cursor and exits the operation
- **WHEN** the caller attempts a digit-run read, a two-byte read, or a newline read on the corresponding scanner
- **THEN** each attempt SHALL invoke the callback with its scanner positioned at `a`
