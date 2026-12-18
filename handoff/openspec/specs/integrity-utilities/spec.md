# integrity-utilities Specification

## Purpose

Define byte-level digest, keyed digest and standard Base64 operations used by SIP authentication, proxy operations and DNS resolution. The contracts cover ordered calls in an active runtime with readable inputs and separate writable outputs, with incremental calculations initialized before zero or more updates and one finalization.

## Requirements

### Requirement: Full MD5 and SHA-1 digest output

MD5 finalization SHALL synchronously write the 16 raw digest bytes defined by RFC 1321 §3. SHA-1 finalization SHALL synchronously write the 20 raw digest bytes defined by RFC 3174 §§4–6. The caller supplies writable storage for the full result.

#### Scenario: Digest of three ASCII bytes

- **GIVEN** separate initialized MD5 and SHA-1 calculations each updated with the three ASCII bytes `abc`
- **WHEN** the caller finalizes each calculation into a destination prefilled with `A5` bytes and larger than its digest
- **THEN** the MD5 output bytes SHALL be `900150983cd24fb0d6963f7d28e17f72`
- **AND** the SHA-1 output bytes SHALL be `a9993e364706816aba3e25717850c26c9cd0d89d`
- **AND** the bytes beyond each digest SHALL retain their initial values

### Requirement: Incremental digest input

MD5 and SHA-1 initialization SHALL start an empty calculation. Each update SHALL contribute exactly the specified number of bytes, in update order. A zero-byte update SHALL leave the accumulated message unchanged.

#### Scenario: Finalize without updates

- **WHEN** the caller finalizes a newly initialized MD5 or SHA-1 calculation without any updates
- **THEN** the MD5 result SHALL be `d41d8cd98f00b204e9800998ecf8427e` or the SHA-1 result SHALL be `da39a3ee5e6b4b0d3255bfef95601890afd80709`, respectively

#### Scenario: Digest a binary message in chunks

- **GIVEN** input bytes `FB FF 00` and initialized MD5 and SHA-1 calculations
- **WHEN** the caller supplies the input as updates of `FB`, zero bytes, and `FF 00` and finalizes each calculation
- **THEN** the MD5 result SHALL be `4117754a5f516e36f34887b8a75534f7` and the SHA-1 result SHALL be `ba0891b0c4a9f175a49079852df2625b345df926`
- **AND** each result SHALL equal that from a single update of all three bytes

### Requirement: Full HMAC output

Single-call calculation and incremental finalization SHALL synchronously write the full RFC 2104 §2 HMAC result in the underlying digest's byte order. HMAC-MD5 SHALL write 16 raw bytes and HMAC-SHA-1 SHALL write 20 raw bytes. The caller supplies writable storage for the full result.

#### Scenario: RFC 2202 case 1 for both algorithms

- **GIVEN** the ASCII message `Hi There` and a key of repeated byte `0B`, 16 bytes for MD5 and 20 bytes for SHA-1
- **WHEN** the caller uses each HMAC variant in both single-call and incremental form with destinations prefilled with `A5` bytes and larger than the respective result
- **THEN** each HMAC-MD5 result SHALL be `9294727a3638bb1c13f48ef8158bfc9d`
- **AND** each HMAC-SHA-1 result SHALL be `b617318655057264e28bc0b6fb378c8ef146be00`
- **AND** the bytes beyond each result SHALL retain their initial values

### Requirement: Counted HMAC input

Each HMAC variant SHALL accept a counted key and a counted message, including zero-length inputs. Incremental initialization SHALL select the key and start an empty message. Incremental updates SHALL contribute the specified bytes in order, and finalization SHALL equal a single-call calculation with the same key and the concatenated message.

#### Scenario: Authenticate binary data across updates

- **GIVEN** key bytes `00 FF 80` and message bytes `FB FF 00`
- **WHEN** the caller calculates an HMAC for each variant in one call and also with incremental updates of `FB FF`, zero bytes, and `00`
- **THEN** for each variant both forms SHALL produce the same RFC 2104 §2 result for the three key bytes and the three message bytes

#### Scenario: Authenticate an empty message with an empty key

- **WHEN** the caller uses a zero-byte key and a zero-byte message in each single-call HMAC form and finalizes each incremental form initialized with the same key and no message updates
- **THEN** both HMAC-MD5 forms SHALL produce `74e6f7298a9c2d168935f58c001bad88`
- **AND** both HMAC-SHA-1 forms SHALL produce `fbdb1d1b18aa6c08324b7d64b71fb76370690e1d`

### Requirement: HMAC key block boundary

HMAC-MD5 and HMAC-SHA-1 SHALL use the key as supplied when its length is at most 64 bytes. For a key longer than 64 bytes, the result SHALL equal using the corresponding raw digest of that key as the HMAC key, as specified by RFC 2104 §2.

#### Scenario: Keys at and above the block size

- **GIVEN** the ASCII message `abc` and keys of 64 and 65 bytes each filled with `AA`
- **WHEN** the caller computes each HMAC variant for both keys
- **THEN** the result for the 64-byte key SHALL match the RFC 2104 §2 result computed with all 64 key bytes directly
- **AND** the result for the 65-byte key SHALL equal that computed using the raw digest of its 65 bytes as the key

#### Scenario: RFC 2202 case 6 with an 80-byte key

- **GIVEN** a key of 80 bytes each equal to `AA` and the ASCII message `Test Using Larger Than Block-Size Key - Hash Key First`
- **WHEN** the caller computes each HMAC variant using both the single-call and incremental forms
- **THEN** the HMAC-MD5 result SHALL be `6b1ab7fe4bd7bf8f0b62e6ce61b9d0cd`
- **AND** the HMAC-SHA-1 result SHALL be `aa4ae5e15272d00e95705637ce8a3b55ed402112`

### Requirement: Digest context reuse after completion

Reinitializing a finalized MD5, SHA-1, HMAC-MD5, or HMAC-SHA-1 calculation SHALL begin a fresh calculation. For HMAC, the new initialization SHALL select the key supplied for that calculation.

#### Scenario: Reuse a completed calculation

- **GIVEN** a completed calculation for `abc` in each digest and HMAC variant, using the ASCII key `first` for HMAC
- **WHEN** the caller reinitializes each calculation, using the ASCII key `second` for HMAC, and updates it with `Hi There` before finalizing
- **THEN** each result SHALL equal that of a fresh calculation with the same second input and, for HMAC, the same second key

### Requirement: Standard Base64 encoding

With sufficient destination capacity, standard Base64 encoding SHALL convert the counted input bytes to canonical RFC 4648 §4 output using the standard alphabet, required padding, and no line breaks.

#### Scenario: Encode partial and full groups

- **WHEN** the caller encodes ASCII `f`, ASCII `fo`, and bytes `FB FF 00` separately
- **THEN** the encoded byte sequences SHALL be `Zg==`, `Zm8=`, and `+/8A`, respectively

#### Scenario: Encode a sequence longer than a wrapped line

- **WHEN** the caller encodes 60 zero bytes with sufficient destination capacity
- **THEN** the output SHALL consist of exactly 80 consecutive ASCII `A` bytes

### Requirement: Standard Base64 decoding

With sufficient destination capacity, standard Base64 decoding SHALL consume the counted input span and return the bytes represented by valid RFC 4648 §4 input, including required padding for partial groups.

#### Scenario: Decode partial and full groups

- **WHEN** the caller decodes `Zg==`, `Zm8=`, and `+/8A` separately
- **THEN** the decoded byte sequences SHALL be ASCII `f`, ASCII `fo`, and bytes `FB FF 00`, respectively

### Requirement: Base64 destination sizing

The bounded conversion interface SHALL document how much destination capacity is sufficient for its operations. A caller supplies at least that capacity before conversion. A documented sufficient capacity may exceed the actual number of output bytes.

#### Scenario: Convert using the documented capacity

- **GIVEN** separate writable destinations sized according to the capacity guidance for encoding and decoding
- **WHEN** the caller encodes ASCII `fo` using standard Base64 and decodes that result
- **THEN** encoding SHALL succeed and return four bytes `Zm8=`
- **AND** decoding SHALL succeed and return the two ASCII bytes `fo`

### Requirement: Counted Base64 results

For valid input and sufficient declared writable destination capacity, standard Base64 operations SHALL report success and the actual number of output bytes for encoding and decoding. Each operation SHALL leave destination bytes beyond the output unchanged. An empty input SHALL produce zero output bytes.

#### Scenario: Report the actual count within larger storage

- **GIVEN** a writable destination of 16 bytes filled with `A5` for each operation
- **WHEN** the caller encodes the bytes `FB FF` with standard Base64 and decodes that result
- **THEN** both operations SHALL succeed
- **AND** encoding SHALL report 4 output bytes and decoding SHALL report 2 output bytes
- **AND** all bytes beyond each reported length SHALL remain `A5`

#### Scenario: Process empty input

- **GIVEN** a writable destination of 16 bytes filled with `A5` for each operation
- **WHEN** the caller encodes and decodes a zero-byte input using standard Base64
- **THEN** each operation SHALL succeed and report zero output bytes
- **AND** every destination byte SHALL remain `A5`
