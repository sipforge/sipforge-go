# sip-multipart Specification

## Purpose
MIME multipart bodies carry ordered opaque parts in SIP and preserve both their wire spans and their typed media metadata.

## Requirements

### Requirement: Declared MIME boundary and counted framing

A multipart parser SHALL validate a declared boundary of 1–70 permitted ASCII characters and match it case-sensitively at physical line starts. It SHALL require an opening part and closing delimiter, accept receiver transport padding and a closing delimiter at counted end, and preserve inline marker text. Writers SHALL omit transport padding and reject enclosing boundary collisions.

#### Scenario: Parse a counted boundary with punctuation (handoff sip-multipart 1–4, 6, 8)

- **WHEN** a caller supplies a legal quoted boundary, matching delimiter lines and an exact counted body
- **THEN** the parser SHALL accept the matching markers and retain inline marker text in payloads
- **AND** wrong-case or missing complete framing SHALL return no multipart result

### Requirement: Received multipart storage and representation

Received entities SHALL expose their media descriptor, boundary and borrowed raw body. Immediate parts SHALL retain order, physical headers, effective media type and opaque counted payloads, including transfer-encoded and empty typed parts. Preamble and epilogue SHALL remain in the raw view. A valid multipart SIP body SHALL expose the same representation.

#### Scenario: Preserve physical fields and effective media (handoff sip-multipart 5, 7, 9–15, 34–35)

- **WHEN** a caller parses a SIP or standalone multipart entity containing an untyped part, a nested entity or opaque binary data
- **THEN** those parts SHALL be separately observable in order
- **AND** the raw span SHALL share input storage and contain preamble and epilogue
- **AND** absent Content-Type SHALL default to text/plain or message/rfc822 for digest without adding a received header

### Requirement: Multipart construction and ordered preparation

Construction SHALL copy supplied multipart metadata, generate a boundary when omitted and default absent media to multipart/mixed. The selected boundary SHALL replace any descriptor boundary. A prepared part SHALL retain its supplied body and headers. Appending SHALL retain distinct immediate parts in order, and constructed raw access SHALL report no received octets.

#### Scenario: Construct and append parts (handoff sip-multipart 16–20)

- **WHEN** the caller constructs a multipart with a separately selected boundary and appends prepared parts
- **THEN** the descriptor SHALL retain unrelated parameters, parts SHALL retain identity and order, and raw access SHALL reflect the constructed state
- **AND** a nested multipart SHALL appear as one immediate part

### Requirement: Immediate multipart lookup

Multipart lookup SHALL search after the optional starting part. Media lookup SHALL match exact type and subtype under ASCII folding and ignore parameters. Header lookup SHALL match name under ASCII folding and full value bytewise. Content-ID lookup SHALL accept bare, bracketed and lowercase cid URL forms, decoding URL escapes.

#### Scenario: Resume lookup and resolve a CID (handoff sip-multipart 21–23)

- **WHEN** callers resume searches and provide an equivalent escaped CID form
- **THEN** the matching immediate part SHALL be returned without wildcard expansion or descent to nested parts

### Requirement: Bounded multipart output and metadata

Multipart output SHALL use counted CRLF framing with no terminator and fail for an empty container, short buffer or failing part writer. Parts with media and no explicit type SHALL generate type and length. An explicit type or untyped body SHALL suppress generated part metadata. A supplied length SHALL match emitted octets. SIP output SHALL count complete multipart framing and identify the enclosing boundary.

#### Scenario: Serialize binary and nested parts (handoff sip-multipart 24–31)

- **WHEN** a caller writes a prepared multipart, standalone and in SIP, including binary or nested payloads
- **THEN** the encoder SHALL preserve payload counts, ordered headers and explicit metadata
- **AND** the outer SIP entity SHALL carry the boundary and actual MIME count
- **AND** failures SHALL report zero usable octets

### Requirement: Independent multipart copies

Cloning a part or container SHALL detach supported body and header storage, preserve nested values and use application duplication hooks when supplied. A cloned part SHALL be independently appendable.

#### Scenario: Copy a prepared or received part (handoff sip-multipart 32–33)

- **WHEN** callers copy multipart values and reuse source storage
- **THEN** the copies SHALL preserve the counted payloads, boundary, headers and part order
