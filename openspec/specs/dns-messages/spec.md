# dns-messages Specification

## Purpose
Define counted DNS query construction, independently owned decoded messages and address extraction for explicitly configured resolution.

## Requirements

### Requirement: Write a counted recursive Internet query

The builder SHALL write the supplied transaction ID, recursion desired, a single uncompressed question and zero resource records. It SHALL preserve ordinary label octets and numeric question type, use class IN and treat a final dot as the root terminator. Exact output capacity SHALL suffice. A short buffer SHALL fail.

#### Scenario: Write the exact same question with either final-dot spelling

- **WHEN** a caller writes two otherwise identical queries with and without a final dot
- **THEN** their emitted bytes and lengths SHALL match

### Requirement: Decode the DNS envelope and ordered sections

The decoder SHALL expose the complete flags word and ID, numeric counts and separate ordered sections. It SHALL accept complete NXDOMAIN and TC payloads and reject undersized or incomplete packets. Standard QUERY messages SHALL contain at most one question. Question fields SHALL retain numeric type and class and decode a root name as empty.

#### Scenario: Decode a complete negative reply

- **WHEN** all indicated sections of a DNS NXDOMAIN payload are present
- **THEN** decoding SHALL succeed and preserve its original flags

### Requirement: Decode bounded names and Internet record data

Record decoding SHALL preserve owner, type, class, TTL and encoded RDLENGTH. It SHALL decode Internet A, AAAA, CNAME, NS, PTR and SRV values, supporting earlier whole-name and suffix compression where permitted. The SRV target SHALL be uncompressed. Other record payloads SHALL remain opaque bytes.

#### Scenario: Retain compressed length and expanded target

- **WHEN** a CNAME uses a two-byte pointer to an earlier name
- **THEN** the record SHALL expose its expanded target and original RDLENGTH

### Requirement: Own decoded and selectively duplicated packet storage

Decoded results SHALL survive input-buffer reuse. A packet copy SHALL independently retain ID, flags, order and values. The caller SHALL be able to omit each section independently, setting its count to zero.

#### Scenario: Duplicate complementary sections

- **WHEN** two callers select complementary sets of sections
- **THEN** each SHALL keep only its selected sections and survive release of the source

### Requirement: Extract direct and bounded aliased addresses

The extractors SHALL select direct answers or follow at most two consecutive CNAME links. They SHALL match ASCII case-insensitively and return the original question name and immediate alias. The IPv4 operation SHALL select A. The generic operation SHALL retain both families. Both SHALL keep answer order and duplicates and return the prefix that fits caller storage.

#### Scenario: Retain a differently cased terminal owner and repeated addresses

- **WHEN** an answer names the terminal owner with different ASCII case and repeats eligible addresses
- **THEN** the result SHALL retain their order and the original question and immediate alias spellings

### Requirement: Distinguish missing and incompatible address answers

Empty answers or a CNAME without an address SHALL report no answer. Additional records SHALL NOT substitute for an answer. The IPv4 extractor SHALL reject an AAAA-only direct answer. Successful result names and addresses SHALL remain usable independently of the parsed packet.

#### Scenario: Additional address without an answer

- **WHEN** an address is available only in the additional section
- **THEN** extraction SHALL report no answer
