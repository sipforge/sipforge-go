# dns-messages Specification

## Purpose

Define the in-memory construction and decoding of DNS messages and the extraction of address results from decoded answers. The address-extraction scenarios use complete IN responses with NOERROR and TC clear. Successful IPv4-specific extraction covers A answers. Successful generic extraction covers A, AAAA or both. Eligible records follow the question directly or occur at the terminal owner after one or two consecutive CNAME links.

## Requirements

### Requirement: Standard query envelope

With sufficient caller-provided output capacity, the query builder SHALL encode a standard QUERY with the supplied 16-bit transaction ID, recursion desired, one question, and zero answer, authority, and additional records. All other header flag bits SHALL be clear. Header fields SHALL use network byte order as defined in RFC 1035 §4.1.1.

#### Scenario: Build a recursive query

- **GIVEN** a writable buffer with capacity for a query for `Example.test`
- **WHEN** the caller builds an A query with transaction ID `0x1234`
- **THEN** the header SHALL contain ID `0x1234`, flags `0x0100`, and section counts 1, 0, 0, and 0 in network byte order

### Requirement: Single Internet-class question

For an ordinary non-root dotted name, the builder SHALL encode the supplied name as uncompressed length-prefixed labels followed by a zero root terminator, preserving the label octets. It SHALL encode the supplied numeric question type and class IN (1) as 16-bit network-order values, following RFC 1035 §§3.1 and 4.1.2.

#### Scenario: Preserve the label octets and numeric type

- **GIVEN** caller storage with ample capacity
- **WHEN** the caller builds a query for `_sip._udp.Example.test` with type SRV (33) and queries for `Example.test` with types A (1), AAAA (28), and CAA (257)
- **THEN** each query SHALL contain the input labels with their original case and any underscores, the supplied type number, and class IN

#### Scenario: Optional final dot with ample capacity

- **GIVEN** caller storage with ample capacity for both queries
- **WHEN** the caller builds otherwise identical queries for `Example.test` and `Example.test.`
- **THEN** both queries SHALL encode identical question names

### Requirement: Query output capacity and length

The query builder SHALL report the emitted byte count on success. For ordinary non-root dotted names without a final dot, the encoded query length SHALL suffice as the caller-provided capacity, and smaller capacity SHALL fail to produce a successful query.

#### Scenario: Exact capacity and one byte less

- **GIVEN** an ordinary A question for `Example.test` without a final dot, whose complete wire query occupies 30 octets
- **WHEN** the caller builds the query with declared capacities of 30 and 29 octets
- **THEN** the first call SHALL succeed and report a length of 30 octets
- **AND** the second call SHALL fail

### Requirement: Decoded DNS envelope

Given a complete valid DNS payload beginning at the DNS header, the decoder SHALL expose the transaction ID, complete flags word, four numeric section counts, and each section's entries in wire order, as defined in RFC 1035 §§4.1.1–4.1.3. A zero count SHALL yield an empty section.

#### Scenario: Decode separate sections in wire order

- **GIVEN** a complete response with one question, two distinct answers, zero authority records, and one additional record
- **WHEN** the caller decodes the response
- **THEN** the decoded ID and flags SHALL equal their wire values
- **AND** the four section counts SHALL be 1, 2, 0, and 1
- **AND** the question and additional record SHALL appear in their own sections, both answers SHALL retain wire order, and the authority section SHALL be empty

### Requirement: Decoded question fields

The decoder SHALL expose a question's decoded name, numeric type, and numeric class. Ordinary non-root names SHALL use dot-separated labels without the terminating root dot, and the root name SHALL be empty.

#### Scenario: Decode a root question outside class IN

- **GIVEN** a complete DNS message with a root question of type TXT (16) and class CH (3)
- **WHEN** the caller decodes the message
- **THEN** the question SHALL have an empty name, type 16, and class 3

### Requirement: Decode status and DNS response flags

A complete DNS response carrying NXDOMAIN or the truncation flag SHALL decode successfully when its indicated sections are complete. The decoded flags SHALL preserve the DNS outcome.

#### Scenario: Complete payloads carrying negative or truncated results

- **GIVEN** a structurally complete NXDOMAIN response and a structurally complete response with TC set
- **WHEN** the caller decodes each response
- **THEN** both decode operations SHALL succeed
- **AND** the first decoded flags SHALL retain RCODE 3 and the second decoded flags SHALL retain TC

### Requirement: Incomplete DNS header

The decoder SHALL reject a payload shorter than the 12-octet DNS header with an input-size error.

#### Scenario: Eleven-octet payload

- **WHEN** the caller supplies an 11-octet payload
- **THEN** decoding SHALL fail with an input-size error

### Requirement: Decoded message storage lifetime

A decoded message SHALL remain usable in its caller-supplied result storage while that storage remains valid, independently of subsequent reuse of the input buffer.

#### Scenario: Reuse the wire input buffer

- **GIVEN** a complete DNS message in caller-owned input storage with a named question, named answers, an IN address record and an unrecognized IN record carrying opaque RDATA
- **WHEN** the caller decodes it into separate result storage and overwrites the input buffer
- **THEN** the decoded names, address bytes and opaque RDATA SHALL remain available with their original values

### Requirement: Independent packet duplication

Packet duplication SHALL preserve the transaction ID, flags, and ordered entries and counts of retained sections. The caller SHALL be able to omit each section independently, yielding an empty section with count zero. With no omissions, all sections SHALL be retained. Duplication into distinct result storage SHALL preserve the source and leave copied contents usable after the source storage is released.

#### Scenario: Retain all sections

- **GIVEN** a parsed packet with entries in all four sections and separate valid destination storage
- **WHEN** the caller duplicates it with no omissions
- **THEN** the copy SHALL retain the ID, flags, and original counts and ordered entries of all four sections

#### Scenario: Omit complementary pairs of sections

- **GIVEN** a parsed packet with distinct entries in all four sections and two independent destinations
- **WHEN** the caller duplicates it once omitting question and authority and once omitting answer and additional
- **THEN** each copy SHALL have zero counts and empty entries only for its omitted sections
- **AND** each copy SHALL retain the source ID and flags and the counts, order and field values of its retained entries
- **AND** the source SHALL remain intact and both copies SHALL remain usable after release of source storage

### Requirement: Resource record metadata

The decoder SHALL expose each record's owner name, numeric type, numeric class, TTL, and RDLENGTH. RDLENGTH SHALL retain the encoded RDATA size in octets, including when a decoded name is longer than its compressed encoding, as defined in RFC 1035 §§4.1.3–4.1.4.

#### Scenario: Metadata for a compressed CNAME

- **GIVEN** an IN CNAME record with TTL 300 and RDATA consisting of a two-octet pointer to an earlier name
- **WHEN** the caller decodes the response
- **THEN** the record SHALL expose its owner name, type 5, class 1, TTL 300, and RDLENGTH 2

### Requirement: Decoded owner and domain names

The decoder SHALL present ordinary non-root owner names and IN CNAME, NS, and PTR target names as dot-separated labels with original case and no final dot. It SHALL accept the RFC 1035 §4.1.4 encodings of these names using a whole-name or suffix pointer to a previous occurrence, including an earlier name that itself uses a pointer.

#### Scenario: Whole-name and suffix compression

- **GIVEN** a complete response whose question names `Example.test`
- **AND** an IN A answer owner encodes the label `Host` followed by a pointer to the question name
- **AND** an IN CNAME answer for `Example.test` uses a whole-name pointer for its owner and a pointer to that A record's owner for its target
- **WHEN** the caller decodes the response
- **THEN** the decoded A owner SHALL be `Host.Example.test`
- **AND** the decoded CNAME owner and target SHALL be `Example.test` and `Host.Example.test`, respectively

### Requirement: Decoded Internet address records

The decoder SHALL expose each IN A record as one IPv4 address and each IN AAAA record as one IPv6 address, preserving the address octets in network order. The formats are defined in RFC 1035 §3.4.1 and RFC 3596 §§2.1–2.2.

#### Scenario: Decode both address families

- **GIVEN** a complete response with an IN A record carrying `192.0.2.7` and an IN AAAA record carrying `2001:db8::7`
- **WHEN** the caller decodes the response
- **THEN** the corresponding record data SHALL expose those IPv4 and IPv6 values with the address octets in wire order

### Requirement: Decoded Internet domain-name records

The decoder SHALL expose the canonical name from IN CNAME, the authoritative name server name from IN NS, and the pointed-to domain name from IN PTR as the typed values of their records, following RFC 1035 §§3.3.1 and 3.3.11–3.3.12.

#### Scenario: Distinguish three domain-name records

- **GIVEN** a complete message with IN CNAME, NS, and PTR records directed to `host.example.test`, `ns.example.test`, and `reverse.example.test`, respectively
- **WHEN** the caller decodes that message
- **THEN** the three typed values SHALL contain the respective canonical name, server name, and pointed-to name

### Requirement: Decoded Internet SRV records

The decoder SHALL expose the unsigned 16-bit priority, weight, and port and the target name of an IN SRV record with the uncompressed Target encoding specified in RFC 2782. A root Target SHALL decode as an empty target name.

#### Scenario: Service target fields

- **GIVEN** a complete response containing an IN SRV record with priority 10, weight 20, port 5060, and uncompressed Target `Sip.example.test`
- **WHEN** the caller decodes the response
- **THEN** the typed SRV data SHALL contain priority 10, weight 20, port 5060, and target `Sip.example.test`

#### Scenario: Root service target

- **GIVEN** a complete response containing an IN SRV record whose Target is the root label
- **WHEN** the caller decodes the response
- **THEN** the typed SRV data SHALL contain an empty target name

### Requirement: Opaque resource record data

For a well-formed IN record of an unrecognized type, the decoder SHALL expose its RDATA as the opaque byte sequence of the declared length and SHALL continue decoding subsequent records.

#### Scenario: Unknown type before an address record

- **GIVEN** a complete response containing an IN record of a type unrecognized by the decoder with three RDATA octets, followed by an IN A record
- **WHEN** the caller decodes the response
- **THEN** the first record SHALL retain those three octets unchanged
- **AND** the following record SHALL expose its IPv4 address

### Requirement: Direct address extraction

For a supported direct answer with sufficient result capacity, the IPv4-specific extractor SHALL return the queried name, an empty alias, and the IN A values when the answers contain only eligible A records. The generic extractor SHALL return the queried name, an empty alias, and the addresses with their families when the answers contain only eligible A or AAAA records.

#### Scenario: Direct results for each extractor

- **GIVEN** an Internet-class address question and a direct answer for the queried owner
- **WHEN** the caller extracts an A answer using either operation or an AAAA answer using the generic operation
- **THEN** the result SHALL contain the queried name, an empty alias, and the address from the answer
- **AND** the generic result SHALL identify the corresponding IPv4 or IPv6 family

### Requirement: Aliased address extraction

For a supported response with one or two consecutive CNAME links from the queried owner followed only by eligible records of the terminal owner, each extractor SHALL return the queried name, the immediate CNAME target as the alias, and the terminal address values. The eligible set consists of A for the IPv4-specific extractor and A or AAAA for the generic extractor. ASCII letter case SHALL be ignored when matching DNS names, consistent with RFC 4343 §3.

#### Scenario: Two links with a differently cased terminal owner

- **GIVEN** a parsed response that links `alias.example.test` to `First.example.test` and then to `Last.example.test`, followed by an IN A answer for `last.example.test`
- **AND** result capacity is sufficient
- **WHEN** the caller uses either address extractor
- **THEN** it SHALL return `alias.example.test` as the queried name, `First.example.test` as the alias, and the address of `last.example.test`

### Requirement: Bounded ordered extraction

For a supported response with only the applicable A or AAAA records at the address owner, each extractor SHALL return eligible addresses in answer order up to its configured positive result capacity, retaining duplicates. An answer with more eligible addresses than capacity SHALL yield a successful result containing the prefix that fits.

#### Scenario: Mixed-family order for the generic extractor

- **GIVEN** a parsed response with direct A and AAAA answers for the queried owner and generic result capacity of at least two
- **WHEN** the caller extracts the addresses with the generic operation for each of the two record orders
- **THEN** the output addresses and families SHALL follow the input answer order

#### Scenario: More entries than result capacity

- **GIVEN** an extractor with configured capacity N of at least two
- **AND** a parsed response containing N + 1 eligible IN A answers in a known order, with duplicate address values among the first N
- **WHEN** the caller extracts the addresses
- **THEN** the operation SHALL succeed and return the first N addresses in that order, including the duplicate entries

### Requirement: Address extraction failures

Each extractor SHALL report no answer when the answer section is empty, even if a matching address exists in the additional section, or when the answer section contains only a CNAME for the query. The IPv4-specific extractor SHALL report an invalid answer for an AAAA-only direct answer.

#### Scenario: Address exists only in additional data

- **GIVEN** a parsed response with an A question, an empty answer section, and a matching IN A record in the additional section
- **WHEN** the caller uses either extractor
- **THEN** the operation SHALL report no answer

#### Scenario: Alias without an address

- **GIVEN** a parsed response whose only answer is a CNAME for the queried owner and whose other sections contain no address records
- **WHEN** the caller uses either extractor
- **THEN** the operation SHALL report no answer

#### Scenario: IPv6-only direct answer passed to the IPv4 extractor

- **GIVEN** a parsed direct response whose only answer is an IN AAAA record for the queried owner
- **WHEN** the caller invokes the IPv4-specific extractor
- **THEN** it SHALL report an invalid answer

### Requirement: Extracted address result lifetime

Address extraction SHALL complete synchronously and store the successful result in caller-owned result storage. After the call, the query name, alias when populated, and addresses SHALL remain usable for the lifetime of that storage independently of the parsed message.

#### Scenario: Release parsed data after extraction

- **GIVEN** a parsed response with an eligible A answer after a CNAME and independent result storage with sufficient capacity
- **WHEN** the caller extracts the result and releases the parsed message storage
- **THEN** the query name, alias, and address values SHALL remain available in the result storage
