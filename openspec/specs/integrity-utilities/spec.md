# integrity-utilities Specification

## Purpose
Define the counted digest, keyed digest and standard Base64 operations shared by protocol consumers.

## Requirements

### Requirement: Counted raw digest results

In legacy interoperability profiles requiring MD5 or SHA-1, a digest SHALL incorporate exactly the counted updates in order and append the full raw 16-byte or 20-byte result respectively. Empty updates SHALL leave the calculation unchanged. Reinitialization SHALL begin with an empty message.

#### Scenario: Known vectors and destination guards (handoff integrity-utilities 1–2, 6)

- **WHEN** a caller digests an empty message, ASCII text or binary data in separate chunks
- **THEN** the results SHALL match the algorithm's independent expected bytes and preserve unused caller storage
- **AND** reinitialization after a completed digest SHALL give the same result as a fresh calculation for the new message

### Requirement: Counted raw HMAC results

In legacy interoperability profiles requiring HMAC-MD5 or HMAC-SHA-1, the result SHALL contain the full raw digest of the counted key and message. Incremental feeding SHALL match a single write of the same data. The key handling SHALL follow RFC 2104 for block-sized keys and keys longer than the block size. A new calculation with a different key SHALL use that key.

#### Scenario: Known, empty and block-boundary HMAC inputs (handoff integrity-utilities 3–6)

- **WHEN** a caller uses a reference vector, an empty key and message, binary data or a key at or above the block boundary
- **THEN** the result SHALL match the expected bytes and the incremental and single-write forms SHALL agree
- **AND** finalization SHALL preserve destination bytes beyond the full result

### Requirement: Counted standard Base64

Valid standard Base64 SHALL use the RFC 4648 alphabet and required padding, with encoded output containing no added line breaks. Conversion into sufficiently sized separate caller storage SHALL report the actual output count and preserve unused storage. Empty input SHALL produce zero bytes.

#### Scenario: Exact counts and untouched storage (handoff integrity-utilities 7–10)

- **WHEN** the caller encodes and decodes canonical examples for both padding lengths, complete groups, a long unwrapped input and an empty input
- **THEN** each result SHALL have the exact expected bytes and reported count
- **AND** a destination sized by the documented sufficient capacity SHALL succeed, even when the actual result is shorter than that capacity
- **AND** prefix guards, suffix guards and unused writable bytes SHALL remain unchanged
