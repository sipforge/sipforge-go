## ADDED Requirements

### Requirement: Wire entity counts and media

Encoded messages SHALL emit exactly one length field using the selected canonical or compact spelling. Its decimal value SHALL count every body octet. An encoded nonempty body SHALL include Content-Type or its compact form.

#### Scenario: Write and frame a binary entity (handoff sip-message-envelope 27–28)

- **WHEN** a caller writes a body containing zero octets and CRLF using explicit or generated entity metadata
- **THEN** the announced count SHALL equal the written body length
- **AND** the wire SHALL carry the selected length spelling and the body's media type

### Requirement: Frame the first stream message

Stream framing SHALL start at the supplied message start, include the header separator, and select the first message ending after its declared body. Discovery SHALL accept canonical Content-Length or compact `l` without ASCII case sensitivity. The caller SHALL remove any leading stream CRLF preamble before discovery.

#### Scenario: Read complete and adjacent stream frames (handoff sip-message-envelope 29)

- **WHEN** the caller submits a zero-length frame or a nonempty frame followed by another message
- **THEN** the result SHALL end after the declared body and leave the input and later frame unchanged

### Requirement: Distinguishable stream framing failures

Stream framing SHALL report incomplete data when a legal message prefix ends before its complete header section or declared body. It SHALL distinguish a missing field, an invalid or repeated field, and an excessive size. A declared extent SHALL be checked against limits before conversion to an allocation size or indexing the body.

#### Scenario: Split a stream frame and reject invalid lengths (handoff sip-message-envelope 30–32)

- **WHEN** a message is split within the start line, header section or body
- **THEN** the boundary operation SHALL report incomplete input
- **AND** a complete header section with an absent, malformed, repeated or excessive length SHALL return the corresponding framing error

### Requirement: Separate datagram boundary and message extent

Datagram boundary discovery SHALL report the supplied packet length. Datagram body selection SHALL validate the header separator and accept all remaining octets with no declared length. With a single valid length it SHALL select exactly that extent, discarding surplus and reporting a truncation error for a shortage.

#### Scenario: Select a datagram body (handoff sip-message-envelope 33–34)

- **WHEN** a packet contains an undeclared body, a body with extra octets or a body shorter than declared
- **THEN** packet boundary discovery SHALL continue to report the packet length
- **AND** body selection SHALL report the remainder, the declared extent or a truncation error respectively
