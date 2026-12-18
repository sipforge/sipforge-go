# sip-multipart Specification

## Purpose

Define the MIME framing and the observable operations for receiving, creating, inspecting, copying, and encoding multipart SIP bodies.

## Requirements

### Requirement: Declared MIME boundary

A complete MIME multipart entity SHALL declare a boundary parameter as specified by RFC 2045 §5.1 and RFC 2046 §5.1.1. Its value SHALL contain 1 to 70 ASCII characters drawn from letters, digits, space, and the punctuation set `'()+_,-./:=?` and SHALL end in a character other than space. The parameter name is case-insensitive, and the boundary value is case-sensitive. The parameter value SHALL be quoted when its characters require quoting under media-type syntax.

#### Scenario: Quoted boundary with punctuation

- **GIVEN** a multipart media type with `BOUNDARY="Az:7"`
- **WHEN** the declared boundary is interpreted
- **THEN** its value SHALL be `Az:7`
- **AND** a marker with value `az:7` SHALL NOT match it

### Requirement: Complete multipart wire framing

A complete multipart entity SHALL have at least one part and a final closing delimiter under RFC 2046 §5.1.1. Delimiters start at the beginning of a line, with two hyphens followed by the declared boundary. The closing delimiter appends two more hyphens. A part MAY have zero headers or zero payload octets. Opening delimiter lines SHALL end in CRLF. A closing delimiter at the end of the body MAY omit its final CRLF. Senders SHALL omit trailing transport padding.

#### Scenario: One empty part

- **WHEN** a sender forms a complete multipart entity containing one part with zero headers and zero payload octets
- **THEN** the entity SHALL contain an opening delimiter, the empty part, and a closing delimiter

### Requirement: Delimiter recognition at line start

Under RFC 2046 §5.1.1, a MIME receiver SHALL recognize a boundary delimiter only at the beginning of a line. An occurrence of the delimiter text within a line SHALL remain payload.

#### Scenario: Inline delimiter text

- **GIVEN** boundary `Mix7` and the payload line `data--Mix7` followed by the framing CRLF and closing delimiter
- **WHEN** the caller reads the parsed part
- **THEN** its payload SHALL contain the full text `data--Mix7`

### Requirement: Enclosing delimiter integrity

As specified by RFC 2046 §§5.1–5.1.1, a multipart sender SHALL select a boundary for which no enclosed line begins with the enclosing delimiter prefix. A nested boundary SHALL be distinct and SHALL NOT start with its enclosing boundary.

#### Scenario: Nested entity with independent boundaries

- **GIVEN** a sender constructing nested multipart entities with an outer boundary `Outer`
- **WHEN** the sender selects the inner boundary
- **THEN** the inner boundary SHALL differ from `Outer` and SHALL NOT start with `Outer`

### Requirement: Effective part media type

Under RFC 2046 §5.1, a part lacking a Content-Type field SHALL have the effective type text/plain, or message/rfc822 when its enclosing multipart subtype is digest. An effective default SHALL remain distinguishable from a physically present Content-Type field.

#### Scenario: Untyped part in mixed

- **WHEN** a multipart/mixed part contains no Content-Type field
- **THEN** its effective media type SHALL be text/plain
- **AND** the part's received header list SHALL contain no Content-Type field

#### Scenario: Untyped part in digest

- **WHEN** a multipart/digest part contains no Content-Type field
- **THEN** its effective media type SHALL be message/rfc822
- **AND** the part's received header list SHALL contain no Content-Type field

### Requirement: Counted multipart parse

The verified multipart parser profile SHALL accept a writable counted body span with an accessible zero byte after the count, its multipart media descriptor, and options set to zero. The zero byte is outside the body. The parser SHALL recognize a declared boundary supplied as a token or a quoted parameter, including a legal quoted value with punctuation, and accept trailing space or horizontal tab on delimiter lines under RFC 2046 §5.1.1.

#### Scenario: Token delimiter with transport padding

- **GIVEN** a valid counted body for `multipart/mixed; boundary=Mix7` with spaces and horizontal tabs after the opening and closing markers
- **WHEN** the caller parses the body with options zero
- **THEN** the result SHALL expose the enclosed parts

#### Scenario: Quoted delimiter value

- **GIVEN** a valid counted body using `--Az:7` and `--Az:7--` as markers
- **WHEN** the caller parses it with `multipart/mixed; BOUNDARY="Az:7"` and options zero
- **THEN** the result SHALL expose the enclosed parts

#### Scenario: Closing marker ends at the supplied count

- **GIVEN** a writable span containing a valid typed part and a final closing delimiter without CRLF
- **WHEN** the caller parses the body with options zero and a count ending immediately after the final hyphen
- **THEN** the result SHALL expose the part

### Requirement: Received multipart media descriptor

A successful multipart parse SHALL expose the declared multipart type, subtype, and ordinary media parameters. Recognition of the multipart type SHALL be case-insensitive. An unrecognized multipart subtype SHALL still permit generic extraction of immediate parts.

#### Scenario: Extract parts from an unrecognized subtype

- **GIVEN** a counted body with a matching declared boundary and a descriptor of `MULTIPART/x-sample; profile=example` with that boundary
- **WHEN** the caller parses the body with options zero
- **THEN** the result SHALL expose the declared multipart type, the `x-sample` subtype, the `profile=example` parameter, and the enclosed parts

### Requirement: Parse with no matching delimiter

A multipart parse with options zero SHALL return no multipart result for an ordinary counted body containing no delimiter matching its declared boundary.

#### Scenario: Candidate markers with different case

- **GIVEN** a declared boundary `Ab` and a counted body whose only marker lines use `ab`
- **WHEN** the caller parses the body with options zero
- **THEN** the operation SHALL return no multipart result

### Requirement: Received part order

The multipart parser SHALL expose parts in wire order and exclude the preamble and epilogue from the part list.

#### Scenario: Body with preamble and epilogue

- **GIVEN** a complete multipart body with a nonempty preamble, two distinct parts, and a nonempty epilogue
- **WHEN** the caller enumerates the parsed parts
- **THEN** the enumeration SHALL yield exactly the two parts in wire order

### Requirement: Received part headers

The multipart parser SHALL expose a part's received headers in input order and its explicit media description, including the parameters of a supported Content-Type field.

#### Scenario: Typed part with an additional header

- **GIVEN** a part with `Content-Type: application/octet-stream;profile=sample` and a Content-ID field
- **WHEN** the caller examines the parsed part
- **THEN** its headers SHALL expose both fields in their wire order
- **AND** its media description SHALL identify application/octet-stream with parameter `profile=sample`

### Requirement: Opaque part payload

The multipart parser SHALL expose each part's counted payload unchanged, including embedded zero bytes and high-bit octets. Under RFC 2046 §5.1.1, the CRLF immediately before the next delimiter belongs to the framing.

#### Scenario: Payload with a zero byte and a line ending

- **GIVEN** a payload containing `41 00 42 0D 0A` in hexadecimal and another CRLF immediately before its closing delimiter
- **WHEN** the caller reads the parsed payload
- **THEN** the result SHALL contain those five payload octets in order

### Requirement: Part transfer encoding metadata

The multipart parser SHALL expose a part's Content-Transfer-Encoding header and retain the payload in its received encoded form.

#### Scenario: Receive a base64-encoded payload

- **GIVEN** a part with `Content-Transfer-Encoding: base64` and the payload `QQ==`
- **WHEN** the caller inspects the parsed part
- **THEN** the header SHALL expose `base64` and the counted payload SHALL contain the four ASCII octets of `QQ==`

### Requirement: Received raw body span

Raw access on a received multipart body SHALL expose the entire counted multipart span, including its preamble, delimiters, and epilogue. The span SHALL share the supplied body storage. Nonempty payloads and ordinary generic headers MAY also depend on those input bytes. The caller MUST keep the body and result storage live and the input stable while using dependent results.

#### Scenario: Read raw bytes of a received entity

- **GIVEN** a parsed multipart body with a preamble and an epilogue
- **WHEN** the caller obtains its raw body without requesting the boundary
- **THEN** the returned span SHALL refer to the supplied body storage and have the supplied body count
- **AND** its first and last octets SHALL belong to the preamble and epilogue respectively

### Requirement: Received boundary access

The raw accessor SHALL expose the selected semantic boundary value independently of the raw body span.

#### Scenario: Request only the boundary

- **GIVEN** a parsed multipart body with `boundary="Az:7"`
- **WHEN** the caller requests the boundary without requesting the raw body span
- **THEN** the result SHALL be `Az:7`

### Requirement: Multipart representation in received SIP

For a complete SIP message with ordinary supported multipart/mixed media metadata and a valid nonempty multipart body, the complete-message parser SHALL expose the multipart representation for inspecting parts. SIP framing SHALL follow the SIP message envelope capability.

#### Scenario: Read a typed multipart part from a parsed SIP message

- **GIVEN** a complete SIP message with a multipart/mixed Content-Type and a Content-Length covering a complete multipart body
- **AND** that body has one application/octet-stream part
- **WHEN** the caller parses the SIP message and inspects its body
- **THEN** the multipart operations SHALL expose that part with its media description and counted payload
- **AND** the raw span SHALL start at the first body octet and cover the indicated body count

### Requirement: Default multipart construction

Creating a multipart body without a media descriptor SHALL select multipart/mixed. Omitting the boundary argument SHALL generate a nonempty boundary, even when the supplied media descriptor contains a boundary parameter.

#### Scenario: Create with default media and boundary

- **WHEN** the caller creates a multipart body without supplying a media descriptor or boundary
- **THEN** the resulting media descriptor SHALL identify multipart/mixed with a generated nonempty boundary

#### Scenario: Omit the boundary argument with a supplied descriptor

- **GIVEN** a supplied multipart/alternative descriptor containing a boundary parameter
- **WHEN** the caller creates a multipart body without a boundary argument
- **THEN** the result SHALL retain multipart/alternative and contain a single generated nonempty boundary parameter

### Requirement: Supplied multipart construction metadata

Creating a multipart body with a supplied multipart media descriptor and a valid nonempty token boundary SHALL retain that type, subtype, and boundary and retain those values independently of changes to the supplied values. It SHALL retain unrelated media parameters and expose exactly one boundary parameter, using the supplied boundary argument in preference to a boundary in the descriptor.

#### Scenario: Create with a supplied subtype and parameter

- **GIVEN** a multipart/alternative media descriptor with a `profile=sample` parameter and a descriptor boundary `Old7`, and a separate boundary argument `Mix7`
- **WHEN** the caller creates the multipart body and changes the source parameter value
- **THEN** the created body SHALL retain multipart/alternative, `profile=sample`, and boundary `Mix7`

### Requirement: Raw access on a created multipart body

Raw access on a created multipart body SHALL expose the selected boundary and report zero received octets.

#### Scenario: Read raw access after construction

- **WHEN** the caller creates a multipart body and appends a part
- **THEN** raw access SHALL still report zero received octets and expose the selected boundary

### Requirement: Multipart append order and iteration

Appending distinct prepared parts SHALL make those same immediate parts observable in append order. Iteration SHALL return no part from an empty container or after the last part. The caller SHALL keep the container, its attached parts and payloads live while performing synchronous traversal, lookup, duplication and writing.

#### Scenario: Iterate an empty container

- **GIVEN** a newly created multipart body
- **WHEN** the caller asks for its first part before appending
- **THEN** the operation SHALL return no part
#### Scenario: Iterate two appended parts

- **GIVEN** a multipart body to which the caller appended part A and then part B
- **WHEN** the caller requests the first and successive parts
- **THEN** the results SHALL be A, B, and no part in that order

### Requirement: Multipart part preparation

A newly created part SHALL expose an empty header collection and an absent body. A part prepared for appending SHALL have a supplied body and MAY carry per-part headers. Appending a prepared part SHALL retain the supplied body and headers as one part.

#### Scenario: Prepare and append a part

- **GIVEN** an empty destination container and a newly created part with an empty header collection and no body
- **WHEN** the caller attaches a counted text body, adds a Content-ID field, and appends the part
- **THEN** the first part SHALL be that prepared part with its attached body and Content-ID

#### Scenario: Append a nested multipart as one part

- **GIVEN** an outer multipart and a prepared part with an inner multipart body
- **WHEN** the caller appends the prepared part and iterates the outer body
- **THEN** the outer iteration SHALL expose the inner multipart as one immediate part

### Requirement: Multipart lookup by media type

Media-type lookup SHALL find the first immediate part after the supplied starting part from that container, or from the first part when no start is supplied, whose type and subtype both match without regard to ASCII case. Parameters SHALL NOT filter the results. A query with a wildcard subtype SHALL NOT expand to match a concrete subtype.

#### Scenario: Resume media lookup with case and parameter differences

- **GIVEN** two application/octet-stream parts with different `profile` parameters
- **WHEN** the caller searches for `APPLICATION/OCTET-STREAM` with a different `profile` starting after the first part
- **THEN** the result SHALL be the second part

#### Scenario: Wildcard query

- **GIVEN** a multipart body whose only part is application/octet-stream
- **WHEN** the caller searches for `application/*` from the beginning
- **THEN** the operation SHALL return no part
#### Scenario: End of media type search

- **GIVEN** a multipart body whose only part is application/octet-stream
- **WHEN** the caller searches for application/octet-stream starting after the only part
- **THEN** the operation SHALL return no part

### Requirement: Multipart lookup by header

Lookup by header object or by name and value SHALL find the first matching immediate part, beginning after the supplied starting part from that container or at the first part when no start is supplied. For ordinary generic headers, the name SHALL match without regard to ASCII case, and the full value SHALL match case-sensitively. A search with no match SHALL return no part.

#### Scenario: Resume header lookup

- **GIVEN** two parts with `X-Example: Sample Value`
- **WHEN** the caller searches for `x-example` and value `Sample Value` starting after the first part
- **THEN** the result SHALL be the second part

#### Scenario: Header value with different case

- **GIVEN** a part with `X-Example: Sample Value`
- **WHEN** the caller separately searches for `X-Example` with values `sample Value` and `Sample`
- **THEN** the operation SHALL return no part

### Requirement: Multipart lookup by Content-ID

Content-ID lookup SHALL return the first matching immediate part or absence. It SHALL accept a CID URI or a string containing a bare identifier, a bracketed identifier, a lowercase `cid:` URL, or a bracketed lowercase `cid:` URL. The URL form SHALL resolve percent-encoded identifier octets under RFC 2392 §2.

#### Scenario: Equivalent forms of a Content-ID

- **GIVEN** a part with Content-ID `<Part@example.test>`
- **WHEN** the caller separately searches for `Part@example.test`, `<Part@example.test>`, `cid:Part@example.test`, and `<cid:Part@example.test>`
- **THEN** each search SHALL return the same part

#### Scenario: Escaped slash in a CID URL

- **GIVEN** a part with Content-ID `<part/one@example.test>`
- **WHEN** the caller searches for `cid:part%2Fone@example.test`
- **THEN** the result SHALL be that part

#### Scenario: Different Content-ID local part

- **GIVEN** a part with Content-ID `<Part@example.test>`
- **WHEN** the caller searches for `cid:part@example.test`
- **THEN** the result SHALL be no part

### Requirement: Counted standalone multipart output

With sufficient destination capacity, a standalone write of a supported nonempty multipart body with a token boundary SHALL emit the opening and closing delimiters and the parts in order, preserving their counted payloads and using CRLF for delimiter lines and to separate part headers from payloads. The returned octet count SHALL cover the serialized multipart entity and require no appended zero terminator.

#### Scenario: Write two parts with opaque bytes

- **GIVEN** two appended parts with distinct payloads, one containing an embedded zero byte, and a supplied boundary `Mix7`
- **WHEN** the caller writes the multipart body to a sufficiently large destination
- **THEN** the written span SHALL contain both complete parts in append order and delimiters for `Mix7`
- **AND** the written span SHALL preserve each payload byte and include the closing delimiter
- **AND** the return value SHALL count the multipart entity octets without a terminator

### Requirement: Multipart output capacity failure

A standalone write SHALL report failure when the destination cannot hold the multipart output. A later write of the same body to a sufficiently large destination SHALL be permitted.

#### Scenario: Retry after an insufficient destination

- **GIVEN** an ordinary nonempty multipart body with fixed payloads and boundary that serializes into N octets in a sufficiently large buffer
- **WHEN** the caller writes the same body to a destination of N minus one octets
- **THEN** the operation SHALL report failure
- **AND** a later write of the same body with the original sufficient capacity SHALL again succeed with N octets

### Requirement: Empty multipart output failure

A standalone write of a constructed multipart body with no parts SHALL report failure.

#### Scenario: Write immediately after construction

- **WHEN** the caller writes a newly created multipart body before appending any parts
- **THEN** the operation SHALL report failure

### Requirement: Attached part writer failure

A multipart write SHALL report failure when an attached part body writer reports failure.

#### Scenario: Attached writer returns failure

- **GIVEN** an appended supported part whose body writer reports failure
- **WHEN** the caller writes the enclosing multipart body
- **THEN** the enclosing write SHALL report failure

### Requirement: Generated part metadata on output

For a supported part with a specified body media type and no explicit Content-Type or Content-Length fields, the multipart writer SHALL preserve supplied ordinary part headers, including Content-ID. It SHALL emit a Content-Type for the media description and a Content-Length for the octets emitted as that part's payload.

#### Scenario: Generate metadata for a binary part

- **GIVEN** a part with body type application/octet-stream, payload bytes `41 00 42` in hexadecimal, a supplied Content-ID, and no explicit Content-Type or Content-Length
- **WHEN** the caller writes the enclosing multipart body
- **THEN** the part SHALL retain the supplied Content-ID and contain Content-Type application/octet-stream and Content-Length three

#### Scenario: Generate metadata for a nested multipart part

- **GIVEN** a prepared part carrying an inner multipart body with its own token boundary and no explicit Content-Type or Content-Length
- **WHEN** the caller writes the outer multipart body
- **THEN** the part's generated Content-Type SHALL identify the inner boundary
- **AND** its Content-Length SHALL count the complete serialized inner multipart, including its delimiter lines

### Requirement: Explicit part metadata on output

For a supported part with caller-supplied Content-Type accurately describing the payload, the writer SHALL use that field and omit generated Content-Type and Content-Length. If the caller also supplies an accurate Content-Length, the writer SHALL preserve it.

#### Scenario: Write a part with explicit metadata

- **GIVEN** a part carrying three payload octets and explicit Content-Type application/octet-stream and Content-Length three
- **WHEN** the caller writes the enclosing multipart body
- **THEN** the serialized part SHALL carry the supplied media type and length exactly once each

#### Scenario: Write a part with explicit type alone

- **GIVEN** a supported part with an accurate explicit Content-Type and no explicit Content-Length
- **WHEN** the caller writes the enclosing multipart body
- **THEN** the serialized part SHALL carry the supplied Content-Type and contain no Content-Length

### Requirement: Untyped part metadata on output

For a supported part with no body media description, the multipart writer SHALL emit the supplied headers and payload without generating a Content-Type or Content-Length for the part.

#### Scenario: Write an untyped part with a generic header

- **GIVEN** a part with counted payload, no body media description, and a supplied generic header
- **WHEN** the caller writes the enclosing multipart body
- **THEN** the serialized part SHALL carry the supplied header and payload without a generated Content-Type or Content-Length

### Requirement: Multipart output in a SIP envelope

When the SIP envelope writer generates entity metadata for a supported multipart body with a token boundary, it SHALL emit an outer Content-Type identifying the multipart media type and boundary and an outer Content-Length counting the complete serialized multipart body. The writer SHALL report the complete envelope count and place the SIP envelope terminator outside that count under the SIP message envelope capability.

#### Scenario: Write a SIP message with generated multipart metadata

- **GIVEN** a supported SIP message carrying a multipart/mixed body with boundary `Mix7` and no explicit outer Content-Type or Content-Length
- **WHEN** the caller writes the SIP message to a destination with sufficient capacity
- **THEN** the outer fields SHALL identify multipart/mixed with boundary `Mix7` and count all multipart body octets including the delimiters
- **AND** the body octets SHALL equal the standalone multipart output for that body
- **AND** the envelope count SHALL exclude the zero byte immediately after the body

### Requirement: Independent multipart part copy

Copying a prepared part with a supported counted body into separate live destination storage SHALL preserve its supplied headers, media description, and opaque counted payload after the source storage is changed or released. The copy SHALL be independently appendable to a different multipart container.

For a caller-supplied body with a duplication operation, the copy SHALL use the body duplication contract of the SIP message envelope capability.

#### Scenario: Use a part copy after release

- **GIVEN** a prepared part with a Content-ID header and a counted application/octet-stream payload containing an embedded zero byte
- **WHEN** the caller copies the part into separate live destination storage, changes the source values, releases its storage, and appends the copy to another container
- **THEN** the copied part SHALL still expose the original header value, media description, and complete payload
- **AND** it SHALL be accessible in the destination container

### Requirement: Independent multipart container copy

Copying a constructed multipart container with supported prepared parts into separate live destination storage SHALL preserve its media descriptor, boundary, and ordered parts after source values are changed and the source storage is released.

#### Scenario: Use a container copy after release

- **GIVEN** a supported multipart body with two typed parts and a token boundary
- **WHEN** the caller copies the container into separate live destination storage, changes the source part values, and releases the source storage
- **THEN** the copy SHALL retain the media descriptor and boundary and expose both parts in their original order with their headers and payloads

### Requirement: Nested multipart part representation

Parsing an outer multipart body with an ordinary typed nested multipart part SHALL expose that inner entity as one part, with its multipart media descriptor and its inner framing retained as counted payload octets.

#### Scenario: Inspect a nested entity as a single outer part

- **GIVEN** a multipart/mixed body containing one typed multipart part with its own distinct boundary and complete inner framing
- **WHEN** the caller parses the outer entity
- **THEN** it SHALL expose exactly one part with the nested media type and the complete inner MIME octets

### Requirement: Received empty typed part

A parsed multipart body SHALL retain a supported part that carries explicit media metadata and zero payload octets.

#### Scenario: Empty part followed by a populated part

- **GIVEN** a complete multipart body containing an empty application/octet-stream part followed by a populated part
- **WHEN** the caller parses and iterates that body
- **THEN** the first item SHALL have the explicit media type and a payload length of zero
- **AND** the populated part SHALL remain the second item
