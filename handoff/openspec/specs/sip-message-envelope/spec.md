# sip-message-envelope Specification

## Purpose

Define the envelope of a SIP message, including the observable results of parsing, header lookup, copying, framing, and writing an encoded message.

## Requirements

### Requirement: Encoded envelope layout

An encoded SIP message SHALL contain one start line, zero or more header rows, and an empty line preceding any body octets, as defined in RFC 3261 §§7 and 25.1. The start line, each physical header line, and the empty line SHALL end with CRLF. A start line MUST NOT contain a fold.

#### Scenario: Empty header section and absent body

- **WHEN** an encoded envelope has a start line and no headers or body
- **THEN** the start line SHALL be followed by two CRLF pairs

### Requirement: Request start-line fields

The message parser SHALL expose the request method, request URI, and request kind for a request line in the SIP/2.0 profile. The wire line SHALL place method, URI, and version in that order with one ASCII space between adjacent fields, as defined in RFC 3261 §§7.1 and 25.1. The method is a case-sensitive token and the URI is an absolute URI without a name-address wrapper.

#### Scenario: Built-in request method

- **WHEN** the caller parses an envelope starting with `INVITE sip:alice@example.net SIP/2.0`
- **THEN** the message SHALL be a request with the recognized method `INVITE` and the selected SIP URI for `alice@example.net`

#### Scenario: Extension request method

- **WHEN** the caller parses an envelope starting with `X-Example sips:alice@example.net SIP/2.0`
- **THEN** the message SHALL expose the extension method spelling `X-Example` and the selected SIPS URI for `alice@example.net`

#### Scenario: Bare telephone URI

- **WHEN** the caller parses a request with `tel:+12025550123` in the Request-URI position
- **THEN** the message SHALL expose the selected telephone URI

#### Scenario: Name-address supplied as request target

- **WHEN** the caller parses a request with `<sip:alice@example.net>` in the Request-URI position
- **THEN** the complete-message parser SHALL fail

#### Scenario: Bare non-URI request target

- **WHEN** the caller parses a request with `example.net` or `*` in the Request-URI position
- **THEN** the complete-message parser SHALL fail

### Requirement: Method identity

The six RFC 3261 base method tokens `INVITE`, `ACK`, `OPTIONS`, `BYE`, `CANCEL`, and `REGISTER` SHALL have distinct identities. Extension method identity SHALL compare token bytes case-sensitively.

#### Scenario: Compare extension methods

- **WHEN** the caller compares two `Team.Sync` methods and compares `Team.Sync` with `team.sync`
- **THEN** the first comparison SHALL indicate equality and the second SHALL indicate inequality

### Requirement: Method token lifetime

The copied method form SHALL retain independent token bytes. The borrowed form SHALL refer to the caller's storage, which must remain live and stable while the result is used. Copying an existing borrowed method into an independent allocation SHALL preserve its token after the original storage is released.

#### Scenario: Copy a borrowed method

- **GIVEN** a borrowed method token `Team.Sync` in caller-owned storage
- **WHEN** the caller copies the method and releases the original storage
- **THEN** the copied token SHALL still be `Team.Sync`

### Requirement: Response start-line fields

The message parser SHALL expose the response kind, numeric status, and reason phrase for a response in the supported SIP/2.0 profile. It treats horizontal whitespace before the first reason character as separator whitespace. The encoded profile uses a three-digit status in the range 100–699 and requires one ASCII space on each side of the status, including before an empty reason phrase, as defined in RFC 3261 §§7.2 and 25.1.

#### Scenario: Supplied reason phrase

- **WHEN** the caller parses an envelope starting with `SIP/2.0 486 Line is busy`
- **THEN** the message SHALL be a response with numeric status 486 and reason phrase `Line is busy`

#### Scenario: Empty reason phrase

- **WHEN** the caller parses a SIP/2.0 response line containing status `200` followed by a space and then CRLF
- **THEN** the message SHALL expose status 200 and an empty reason phrase

#### Scenario: Text and horizontal whitespace in a reason phrase

- **WHEN** an ordinary full response has the start line `SIP/2.0 200 Good\tto go  `, where the escape denotes a literal tab
- **THEN** the reason SHALL preserve the tab and two trailing spaces as `Good\tto go  `
- **AND** a reason containing the UTF-8 spelling `Réussi` SHALL preserve those bytes

#### Scenario: Receive additional separator whitespace before the reason

- **WHEN** the message parser receives a status line containing `SIP/2.0 200   Good`
- **THEN** its parsed reason SHALL be `Good`

### Requirement: SIP version spelling

The encoded SIP/2.0 version token SHALL be recognized without regard to ASCII case and SHALL be emitted as `SIP/2.0`, per RFC 3261 §§7.1, 7.2, and 25.1.

#### Scenario: Receive mixed-case version

- **WHEN** an otherwise well-formed encoded request or response contains `Sip/2.0` in the version position
- **THEN** the parser SHALL accept the version token as SIP/2.0

#### Scenario: Write the version

- **WHEN** a SIP/2.0 request or response is written
- **THEN** the version field SHALL be spelled `SIP/2.0`

#### Scenario: Unsupported version

- **WHEN** the caller parses an otherwise ordinary request or response containing `SIP/3.0` in the version position
- **THEN** the parser SHALL report failure without a message

### Requirement: Standalone response status line

The standalone status-line parser SHALL report success and expose the status code and supplied reason when a valid SIP/2.0 status line in the supported wire profile fills its input. It SHALL accept the end of the counted input as the end of that standalone line and SHALL report failure for a nonnumeric status or an unsupported version.

#### Scenario: Status line ends at input boundary

- **WHEN** the caller supplies `SIP/2.0 200 Accepted here` to the standalone operation without a line ending
- **THEN** the operation SHALL succeed and return status 200 and reason `Accepted here`

#### Scenario: Nonnumeric status code

- **WHEN** the caller supplies `SIP/2.0 abc Unavailable` to the standalone operation
- **THEN** the operation SHALL report failure

### Requirement: Default reason lookup

The default reason lookup SHALL return a reason for a mapped status and a fallback for an unmapped status. A parsed response SHALL preserve its received reason independently of the lookup result.

#### Scenario: Different default and received reasons

- **WHEN** the caller looks up status 200 and parses an ordinary SIP/2.0 response line with status 200 and reason `Accepted here`
- **THEN** the lookup SHALL return `OK` and the parsed response SHALL expose `Accepted here`

### Requirement: Generic header rows

For ordinary single-line generic headers, the message parser SHALL expose one header per row in input order. Each row SHALL retain the input name spelling and value, including UTF-8 bytes, commas, empty values, and trailing horizontal whitespace. Horizontal whitespace adjoining the colon SHALL be accepted under RFC 3261 §§7.3.1 and 25.1. Allowed wire repetitions and value combination depend on the field definition.

#### Scenario: Repeated rows and an empty value

- **WHEN** the caller parses the rows `X-One: a, b`, `X-Two:`, and `x-one: c` in that order
- **THEN** the message SHALL expose three rows with the names `X-One`, `X-Two`, and `x-one` in order and respective values `a, b`, the empty value, and `c`

### Requirement: Header lookup by type

The message SHALL support finding the first header of a requested type from the beginning or at an optional inclusive search position in message order. The search SHALL report no match if no matching row remains.

#### Scenario: Continue by type

- **GIVEN** two rows of the requested type separated by a row of another type
- **WHEN** the caller finds the first matching row and continues from its successor
- **THEN** the lookup SHALL return the two matching rows in order
- **AND** a search beginning at the second match SHALL return that same row

### Requirement: Header lookup by name

The message SHALL support finding the first header by its stored primary name using ASCII case-insensitive comparison, from the beginning or at an optional inclusive search position. A lookup supplied with two names SHALL match either against the stored primary name. The search SHALL report no match if no matching row remains.

#### Scenario: Continue by stored field name

- **GIVEN** generic header rows named `X-Color`, `X-Other`, and `x-color`, in that order
- **WHEN** the caller finds the first row named `X-COLOR` and continues from its successor
- **THEN** the lookup SHALL return the first and third rows in order
- **AND** a search beginning at the third row SHALL return that same row

#### Scenario: Query either supplied name

- **GIVEN** a header with stored primary name `X-Color`
- **WHEN** the caller searches from the beginning for either `X-Size` or `x-color`
- **THEN** the lookup SHALL return the row named `X-Color`

#### Scenario: Match the stored primary name

- **GIVEN** a parsed typed header with stored primary name `Call-ID` and alternate name `i`
- **WHEN** the caller searches by the primary name and then by the alternate name alone
- **THEN** the primary-name search SHALL find the header
- **AND** the alternate name alone SHALL yield no match for that row

### Requirement: Header removal by type

Find-and-remove by type SHALL return and remove only the first matching header from the selected inclusive search position. If the caller supplies no position, selection SHALL begin at the first header.

#### Scenario: Remove one of two matching headers

- **GIVEN** two rows of the requested type
- **WHEN** the caller finds and removes that type from the beginning
- **THEN** the operation SHALL return and remove the first row
- **AND** finding that type again SHALL return the second row

### Requirement: Header unfolding

At the wire boundary, a header continuation consisting of CRLF followed by one or more spaces or horizontal tabs SHALL contribute one space to the logical field value wherever linear whitespace is permitted, per RFC 3261 §§7.3.1 and 25.1 with erratum 7529. The continued value SHALL belong to the same header row.

#### Scenario: Folded generic field

- **WHEN** a wire header contains `X-Note: first` followed by two continuation lines, each introduced by CRLF and a horizontal tab, containing `second` and `third` respectively
- **THEN** the logical field value SHALL include all segments as `first second third`

### Requirement: Recoverable header parse error

The complete-message parser SHALL skip the recoverable malformed rows in the example and return the remaining envelope with valid rows in order. If requested, diagnostics SHALL report errors in encounter order with a category, line, column, and header context when available. Coordinates may be unavailable.

#### Scenario: Continue after a malformed header

- **WHEN** the caller parses `OPTIONS sip:agent@example.net SIP/2.0` followed by `X-Before: present`, `Max-Forwards: many`, `Missing-Colon value`, `X-After: present`, and the empty line, all CRLF-terminated, with diagnostics enabled
- **THEN** the result SHALL retain the start line and the `X-Before` and `X-After` headers in order
- **AND** two syntax diagnostics SHALL identify `Max-Forwards` on line 3 and `Missing-Colon` on line 4

#### Scenario: Diagnostics are optional

- **WHEN** the caller omits diagnostics for the same request and header rows
- **THEN** the parser SHALL return the message with both valid generic headers

### Requirement: Fatal start-line parse error

The complete-message parser SHALL report failure without a message when it cannot parse a start line. If diagnostics are requested, the error SHALL identify request-line or status-line context, with a syntax or invalid-value category appropriate to the observed failure.

#### Scenario: Invalid request version

- **WHEN** the caller supplies `OPTIONS sip:agent@example.net SIP/3.0` as the start line of an otherwise complete message, with diagnostics enabled
- **THEN** the parse SHALL fail without returning a message
- **AND** the diagnostic SHALL identify request-line syntax on line 1

#### Scenario: Invalid response status value

- **WHEN** the caller supplies `SIP/2.0 099 Trying` as the start line of an otherwise complete response, with diagnostics enabled
- **THEN** the parse SHALL fail without returning a message
- **AND** the diagnostic SHALL identify an invalid value in the status line

### Requirement: Structural message parse

The complete-message parser SHALL permit a syntactically valid start line and ordinary generic headers even when transaction-specific headers required by RFC 3261 §8 are absent. A returned message establishes the result of envelope parsing.

#### Scenario: Parse before transaction validation

- **WHEN** the caller parses an ordinary request with a valid start line, a generic header, and a terminating empty line but without a Call-ID
- **THEN** the structural parser SHALL expose the request start line and the generic header

### Requirement: Standalone header value parsing

The standalone header value parser SHALL accept a field name and a counted input span and return the parsed header or a failure outcome. When consumption is requested for a successfully parsed CRLF-terminated row, it SHALL report the consumed extent through the row terminator.

#### Scenario: Parse one field value

- **WHEN** the caller supplies the name `X-Marker` and input ` \tfirst, second\r\nX-Other: later\r\n`, where the escapes indicate literal whitespace
- **THEN** the operation SHALL return a generic header named `X-Marker` with value `first, second`
- **AND** the reported extent SHALL be 17 octets, ending after the first CRLF

### Requirement: Standalone header list recovery

The standalone header-list parser SHALL parse complete header rows into a supplied initialized list. With default recovery, it SHALL skip a recoverably invalid row and continue. With stop-on-error selected, it SHALL report failure and retain the valid prefix already added.

#### Scenario: Continue after a recoverable row

- **WHEN** the caller parses the three rows `X-Before: present`, `Max-Forwards: many` and `X-After: present`, with CRLF between rows and default recovery selected
- **THEN** the operation SHALL return success with the two valid rows in order

#### Scenario: Stop at a recoverable row

- **WHEN** the same row sequence is parsed with stop-on-error selected
- **THEN** the operation SHALL report failure and retain only the valid prefix of the supplied rows

### Requirement: Standalone header list separators

The standalone header-list parser SHALL accept CRLF-delimited generic rows. It SHALL also accept ampersand separation between the supported typed fields in the scenario. A final complete row MAY end at the counted input boundary.

#### Scenario: CRLF-delimited rows with no final separator

- **WHEN** the caller parses `X-First: one`, CRLF, and `X-Second: two`, with the second row ending at the counted input boundary
- **THEN** the list SHALL contain both rows in order

#### Scenario: Ampersand-delimited rows

- **WHEN** the caller parses `Max-Forwards: 70&Content-Length: 0` as a standalone header list
- **THEN** the list SHALL contain the two typed fields in that order

### Requirement: Counted parser input and result lifetime

The envelope parsers SHALL accept live, readable input with a count and an accessible zero terminator immediately after the counted bytes. A parse result MAY refer to the supplied input bytes. Callers MUST keep input and result storage live and the input stable while using a dependent result; the terminator is outside any parsed field or body.

#### Scenario: Parse counted storage

- **WHEN** a caller supplies a complete envelope followed by a zero byte with a count ending immediately before that zero byte
- **THEN** the parser SHALL treat the counted bytes as the supplied envelope and exclude the terminator from the result

### Requirement: Counted body content

A nonempty generic message body SHALL expose its opaque octets, octet count, and associated media type and parameters. The content and count SHALL include any embedded zero bytes. The message parser SHALL obtain the media description from either Content-Type or compact `c`.

#### Scenario: Binary content with a media-type parameter

- **GIVEN** body bytes `41 00 42` in hexadecimal and the media type `application/octet-stream;profile=sample`
- **WHEN** the caller reads the body
- **THEN** the result SHALL expose all three octets and the supplied media type with its `profile` parameter

#### Scenario: Parse compact content type

- **WHEN** the caller parses a complete selected message with one body octet and `c: application/octet-stream;profile=sample`
- **THEN** the parsed body SHALL expose the octet and the stated type, subtype, and parameter

#### Scenario: Parse an unlengthened typed datagram

- **WHEN** the caller supplies the complete extent of a datagram with Content-Type, no Content-Length, and a nonempty packet remainder after the header separator
- **THEN** the parsed body SHALL contain every octet of that remainder

### Requirement: Empty parsed body

The complete-message parser SHALL expose no body when the selected message has zero body octets, even when it supplies an explicit Content-Type.

#### Scenario: Explicit media type with no parsed content

- **WHEN** the caller parses a response with Content-Type, Content-Length zero, and no bytes after the header separator
- **THEN** the parsed message SHALL have no body

### Requirement: Created counted body

Creating a simple text body from supplied media components and counted text SHALL capture those values independently of changes to the caller's supplied strings. Creation SHALL support an input count of zero.

#### Scenario: Edit source strings after creation

- **WHEN** the caller creates a simple text body and then changes the text and media component strings used to create it
- **THEN** the created body SHALL retain the counted text and media components supplied at creation

#### Scenario: Create empty text body

- **WHEN** the caller creates a simple text body from zero input octets
- **THEN** the created body SHALL contain zero octets

### Requirement: Independent message copy

Copying a supported message with a generic counted body SHALL preserve its kind, start-line fields, ordered headers, and body with the media type. A copy in a separate live destination allocation SHALL remain usable after the source storage is released.

#### Scenario: Read a copy after releasing its source

- **GIVEN** a parsed message with repeated generic headers and a counted body
- **WHEN** the caller copies it to a separate live destination and releases the source storage
- **THEN** the copy SHALL retain the start-line fields, header order and values, and body octets and media type

### Requirement: Independent generic body copy

Copying a counted generic body into a separate live destination allocation SHALL preserve its content and media description after the original input and source allocation are released.

#### Scenario: Copy body bytes and media parameters

- **GIVEN** a parsed body containing an embedded zero byte and a media type with a parameter
- **WHEN** the caller copies the body to a separate live destination and releases the input and source allocation
- **THEN** the copied body SHALL retain its octets, count, type, subtype, and parameter

### Requirement: Application body copy

When an application body supplies a duplication callback, a body copy SHALL use the callback's result as its body value. A callback that copies the application value into independent storage SHALL allow the body copy to serialize that value after the original is changed or released.

#### Scenario: Copy an application-supplied body value

- **GIVEN** a body writer that emits the body's current value as octets and a duplication callback that independently copies that value
- **WHEN** the caller copies the body using the callback and then changes the original application value
- **THEN** the copy's writer SHALL still emit the original octets

### Requirement: Content length on the wire

When present, exactly one Content-Length field SHALL express the number of transmitted body octets in decimal digits under RFC 3261 §§7.3.1, 7.3.3, 20.14, and 25.1. The compact spelling `l` is the same field. The count excludes the terminating empty line of the header section and includes all body octets.

#### Scenario: Body includes a zero byte and a line ending

- **WHEN** the encoded body contains `41 00 0D 0A` in hexadecimal
- **THEN** its Content-Length value SHALL be four

#### Scenario: Send one body length

- **WHEN** a sender writes the body length using either the canonical or compact field name
- **THEN** the encoded envelope SHALL contain one length field using the selected spelling

### Requirement: Content type on the wire

Under RFC 3261 §§7.4 and 20.15, an encoded message with a nonempty body SHALL include Content-Type, for which `c` is the compact form. An encoded message with zero body octets MAY include Content-Type to specify the type of the empty entity.

#### Scenario: Nonempty opaque body

- **WHEN** a SIP message with a nonempty body of media type `application/octet-stream` is encoded
- **THEN** a Content-Type field SHALL identify that media type

### Requirement: Stream boundary discovery

For input positioned at the start of a message, the stream boundary operation SHALL report the octet count of the first frame when the complete header section and declared body are present. The count SHALL include the start line, headers, empty line, and declared body. The operation SHALL recognize both canonical Content-Length and compact `l`, as defined in RFC 3261 §§7.5, 18.3, and 20.14.

#### Scenario: First frame in a stream prefix

- **GIVEN** a SIP envelope with `l: 3` followed by three body octets and bytes from a subsequent message
- **WHEN** the caller discovers the stream boundary
- **THEN** the reported extent SHALL end immediately after the third body octet
- **AND** the supplied input SHALL remain unchanged

#### Scenario: Empty stream body

- **WHEN** the supplied message prefix ends at the header separator and declares `Content-Length: 0`
- **THEN** the reported extent SHALL include the separator and end immediately after it

#### Scenario: Stream ingress has skipped a CRLF preamble

- **GIVEN** the stream ingress has skipped complete CRLF pairs before the message start as specified by RFC 3261 §7.5
- **WHEN** the caller submits the span beginning at the start line
- **THEN** the reported extent SHALL count from the start line through the end of the declared body

### Requirement: Incomplete stream prefix

The stream boundary operation SHALL report incomplete data when a message prefix ends within the start line, before the complete header section, or before all declared body octets are available.

#### Scenario: Start line is incomplete

- **WHEN** the stream prefix ends partway through the start line
- **THEN** the boundary operation SHALL report incomplete data

#### Scenario: Header section is incomplete

- **WHEN** the stream prefix ends partway through a header row
- **THEN** the boundary operation SHALL report incomplete data

#### Scenario: One body octet is missing

- **WHEN** a complete header section declares three body octets and only two are available
- **THEN** the boundary operation SHALL report incomplete data

### Requirement: Missing stream content length

The stream boundary operation SHALL report a missing-length outcome for complete headers without Content-Length in canonical or compact form. RFC 3261 §§7.5 and 18.3 require Content-Length for stream framing.

#### Scenario: Complete header section without length

- **WHEN** the input contains a start line and complete header section with no Content-Length field
- **THEN** the boundary operation SHALL report that the required stream length is missing

### Requirement: Invalid stream content length

The stream boundary operation SHALL report an invalid-length outcome when a complete header section contains a nonnumeric Content-Length value.

#### Scenario: Length value is nonnumeric

- **WHEN** the input contains a start line and complete header section with `Content-Length: abc`
- **THEN** the boundary operation SHALL report an invalid length

### Requirement: Datagram boundary discovery

The datagram boundary operation SHALL report the supplied packet's octet count as its extent. A successful extent result establishes the input packet boundary only. SIP datagram body validation is a separate wire operation governed by RFC 3261 §18.3.

#### Scenario: Datagram packet extent

- **WHEN** the caller discovers a boundary in datagram mode for a supplied packet of N octets
- **THEN** the operation SHALL report N octets

### Requirement: Datagram wire body extent

At the datagram wire boundary defined in RFC 3261 §18.3, the body SHALL extend from the header separator to the end of the datagram when Content-Length is absent. When it is present, the body SHALL contain the declared number of octets and surplus octets SHALL be discarded. A datagram with fewer than the declared body octets SHALL be reported as a framing error.

#### Scenario: No declared body length

- **WHEN** a datagram without a Content-Length field contains three octets after the header separator
- **THEN** its wire body SHALL contain all three octets

#### Scenario: Datagram includes surplus octets

- **WHEN** a datagram declares three body octets and contains five after the header separator
- **THEN** its wire body SHALL contain the first three octets
- **AND** the remaining two octets SHALL be discarded

#### Scenario: Datagram is shorter than declared

- **WHEN** a datagram declares three body octets and contains two after the header separator
- **THEN** it SHALL be classified as a framing error

### Requirement: Bounded envelope writing

For a supported outbound message using generated or explicit body metadata, writing with sufficient capacity SHALL produce the matching SIP start line, ordered ordinary generic header rows, selected entity metadata, header separator, and body octets. On success, the operation SHALL report the written message octet count and place a zero terminator immediately after those octets.

#### Scenario: Write a response with a generic header and binary body

- **GIVEN** an outbound response with status 200, reason `Accepted here`, two ordered generic header rows, and body bytes `41 00 42` of type `application/octet-stream`
- **WHEN** the caller writes it to a destination with sufficient capacity
- **THEN** the output SHALL start with `SIP/2.0 200 Accepted here` and CRLF, followed by the two generic header rows in order
- **AND** the envelope SHALL contain one Content-Type and one Content-Length field identifying the type and the count of three
- **AND** the bytes following the header separator SHALL be `41 00 42` and then the terminator
- **AND** the returned count SHALL exclude the terminator

#### Scenario: Write a request without a body

- **GIVEN** an outbound `OPTIONS` request for `sip:alice@example.net` with no body
- **WHEN** the caller writes it to a destination with sufficient capacity
- **THEN** the written envelope SHALL start with `OPTIONS sip:alice@example.net SIP/2.0` and CRLF
- **AND** it SHALL contain one Content-Length field with value zero

#### Scenario: Reparse the ordinary generated envelope

- **GIVEN** a valid outbound request for `sip:alice@example.net` with ordinary generic headers, a typed body with an embedded zero byte, and no caller-supplied Content-Type or Content-Length fields
- **WHEN** the caller writes the message and reparses exactly the reported message octet count
- **THEN** the parsed request SHALL expose the supplied method and URI, the ordinary generic headers in their original order, and the original body bytes and media type

### Requirement: Explicit entity metadata

For an outbound message carrying a body with an empty media type and caller-supplied Content-Type and Content-Length fields that accurately describe the output, the writer SHALL emit the supplied metadata without generating additional fields for the body.

#### Scenario: Caller supplies the type and length

- **GIVEN** an outbound message with a three-octet body with an empty media type, a supplied `Content-Type: application/octet-stream`, and a supplied `Content-Length: 3`
- **WHEN** the caller writes it to a destination with sufficient capacity
- **THEN** the output SHALL contain the supplied Content-Type and Content-Length exactly once each
- **AND** the body SHALL contain the three supplied octets

### Requirement: Application body writer

When an outbound message with a specified body media type and no caller-supplied Content-Type or Content-Length supplies an application body writer, bounded serialization SHALL use the writer's successful output octet count as Content-Length. A failure reported by the writer SHALL fail serialization.

#### Scenario: Writer produces three octets

- **WHEN** the supplied body writer emits three octets and reports a successful count of three
- **THEN** the encoded message SHALL carry those three body octets and declare Content-Length three

#### Scenario: Writer reports failure

- **WHEN** the supplied body writer reports failure during bounded serialization
- **THEN** the serialization operation SHALL fail

### Requirement: Insufficient write capacity

The bounded writer SHALL return failure when the destination is too small and MAY leave partial output. Callers MUST use the destination only on success. A capacity of the wire length plus one byte can be insufficient.

#### Scenario: Destination cannot hold the envelope

- **GIVEN** an outbound SIP/2.0 message and a destination of one octet
- **WHEN** the caller requests a write
- **THEN** the operation SHALL return failure

#### Scenario: Retry after a capacity failure

- **GIVEN** a write of an ordinary outbound message failed because of insufficient capacity
- **WHEN** the caller retries with sufficient capacity
- **THEN** the operation SHALL succeed and return the octet count of the complete message
