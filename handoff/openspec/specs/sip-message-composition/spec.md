# sip-message-composition Specification

## Purpose

Define how callers create and read RFC 3994 composition indications as XML documents and typed SIP bodies.

## Requirements

### Requirement: Composition body media type

A typed SIP composition body SHALL expose the registered media type `application/im-iscomposing+xml` under RFC 3994 §8.1. Its serialized content SHALL represent the same indication as the standalone XML form given the same inputs.

#### Scenario: Render a typed composition body

- **GIVEN** a composing indication with a supplied media hint
- **WHEN** the caller creates a standalone document and a typed SIP body for that indication and renders the body
- **THEN** the body SHALL identify its media type as `application/im-iscomposing+xml`
- **AND** both forms SHALL expose the same state and media hint when parsed

### Requirement: Composition document format

Both construction forms SHALL produce a well-formed UTF-8 XML 1.0 document with root `isComposing` in the namespace `urn:ietf:params:xml:ns:im-iscomposing`, as specified in RFC 3994 §§6–6.1.

#### Scenario: Serialize the composition root

- **WHEN** the caller renders a composition indication created with no optional values
- **THEN** a namespace-aware UTF-8 XML 1.0 reader SHALL accept the document and report `isComposing` in the registered namespace as its root

### Requirement: Composition child sequence

The RFC 3994 §6.1 profile SHALL contain one direct `state` child, followed by at most one each of `lastactive`, `contenttype`, and `refresh` in that relative order. These standard children SHALL use the composition namespace.

#### Scenario: Serialize all standard children

- **GIVEN** an active indication with a supplied activity time, media hint and positive refresh
- **WHEN** the caller renders the indication
- **THEN** the root's children SHALL be `state`, `lastactive`, `contenttype`, and `refresh`, each appearing once in the composition namespace and in that order

### Requirement: Composition element names

The parser SHALL recognize the composition root and standard children by their namespace URI and case-sensitive local names. The parser SHALL accept equivalent bindings using a default namespace or explicit prefixes.

#### Scenario: Parse an equivalent prefixed document

- **WHEN** the caller parses `<c:isComposing xmlns:c="urn:ietf:params:xml:ns:im-iscomposing"><c:state>active</c:state><c:refresh>1</c:refresh></c:isComposing>`
- **THEN** the parse SHALL succeed and expose active state and a refresh of one second

### Requirement: Composition state values

Construction SHALL encode the composing state as `active` and the non-composing state as `idle`. Parsing SHALL expose the composing state for `active` and the non-composing state for `idle` or any other present state token under RFC 3994 §§3.4–3.5.

#### Scenario: Round trip each defined state

- **WHEN** the caller creates and parses one indication for each of the composing and non-composing states
- **THEN** the composing indication SHALL contain `active` and parse as composing
- **AND** the non-composing indication SHALL contain `idle` and parse as non-composing

#### Scenario: Receive an unknown token

- **WHEN** the caller parses an otherwise conforming document containing the state token `paused`
- **THEN** the parse SHALL succeed and expose the non-composing state

### Requirement: Optional last activity time

Construction SHALL include `lastactive` when a last activity time is supplied and omit it when absent. When requested on parsing, a present `lastactive` SHALL yield the XML Schema dateTime text and a missing element SHALL yield no time.

#### Scenario: Represent the supplied activity time

- **GIVEN** a supplied last activity time representing `2026-03-19T13:45:00+02:00`
- **WHEN** the caller constructs a document and parses its rendered XML
- **THEN** the result SHALL expose a dateTime representing that instant

#### Scenario: Receive a lexical UTC offset

- **WHEN** the caller parses a conforming indication with `lastactive` text `2026-03-19T13:45:00+02:00` and requests the time
- **THEN** the returned dateTime text SHALL retain the `+02:00` offset

#### Scenario: Omit the activity time

- **WHEN** the caller constructs an indication without a last activity time and requests the time when parsing it
- **THEN** the XML SHALL omit `lastactive`
- **AND** the parse SHALL expose no time

### Requirement: Optional media hint

Construction SHALL include a supplied `contenttype` media hint in either state and omit it when absent. Parsing SHALL expose present hint text and preserve the distinction between an empty `contenttype` element and an absent one.

#### Scenario: Carry a media hint in an idle indication

- **WHEN** the caller renders an idle indication with the media hint `text/plain` and parses it with the hint requested
- **THEN** the XML SHALL include a `contenttype` child with the text `text/plain`
- **AND** the parse SHALL expose that hint

#### Scenario: Distinguish an empty hint from an omitted one

- **WHEN** the caller constructs a document without a hint and parses it, then parses an otherwise equivalent received document with an empty `contenttype` child
- **THEN** the constructed document SHALL omit `contenttype`
- **AND** the parser SHALL distinguish the omitted hint from the present empty text

### Requirement: Composition text escaping

Serialization SHALL encode legal XML character data so that markup-significant characters in a supplied media hint survive parsing as text.

#### Scenario: Render an ampersand in a media hint

- **WHEN** the caller renders and parses a composition document with the hint `application/vnd.a&b`
- **THEN** the rendered XML SHALL be well formed
- **AND** the parsed hint SHALL be `application/vnd.a&b`

### Requirement: Optional refresh value

Construction SHALL encode a supplied positive `refresh` in seconds for an active indication and omit it for idle or absent refresh. Parsing SHALL accept a present positive refresh in either state and expose it when requested. An absent refresh SHALL yield no value.

#### Scenario: Serialize the smallest positive interval

- **WHEN** the caller constructs and parses an active indication with a refresh of one second
- **THEN** the XML SHALL contain a `refresh` of one second
- **AND** the parse SHALL report a refresh of one second

#### Scenario: Use active-only refresh in construction

- **WHEN** the caller constructs an idle indication with a supplied positive refresh and an active indication without refresh
- **THEN** both documents SHALL omit `refresh`

#### Scenario: Read a present interval from an idle document

- **WHEN** the caller parses a conforming idle document that contains `refresh` of 40 seconds
- **THEN** the parse SHALL expose idle state and a refresh of 40 seconds

#### Scenario: Read an absent interval

- **WHEN** the caller requests refresh while parsing a conforming active indication that omits it
- **THEN** the parse SHALL expose no refresh value
- **AND** if the API uses a caller-supplied output destination, the destination's prior value SHALL be retained

### Requirement: Composition extension elements

The parser SHALL accept foreign-namespace extensions following the standard fields under RFC 3994 §6.1 and MAY ignore them. An extension SHALL leave the standard field results unchanged.

#### Scenario: Read a document with a foreign state element

- **GIVEN** a composition document with a qualified `state` of `active` followed by a foreign-namespace extension with local name `state` and text `idle`
- **WHEN** the caller parses the document
- **THEN** the standard state SHALL be returned as active

### Requirement: Composition parse inputs and requested outputs

The parser SHALL accept a counted XML body and leave its bytes unchanged. The caller MAY independently request or omit each state, time, media hint, and refresh output.

#### Scenario: Request only one optional output

- **GIVEN** a valid counted indication with active state, a media hint, and a positive refresh
- **WHEN** the caller requests only the media hint
- **THEN** the parse SHALL succeed and expose the hint
- **AND** the counted input bytes SHALL remain unchanged

### Requirement: Composition parse failures

The parser SHALL report an XML parse failure for empty or malformed XML. For well-formed XML, it SHALL report an invalid composition document for a wrong root, a missing or repeated direct standard state, repeated or out-of-order standard options, or invalid `lastactive` or `refresh` values. Field outputs are usable after successful parsing.

#### Scenario: Invalid XML bytes

- **WHEN** the caller supplies empty input or a document with an unclosed root
- **THEN** the parser SHALL report an XML parse failure

#### Scenario: Wrong root namespace

- **WHEN** the caller parses a well-formed document whose `isComposing` root has no namespace or uses a foreign namespace
- **THEN** the parser SHALL report an invalid composition document

#### Scenario: Missing direct qualified state

- **WHEN** the caller parses a correctly qualified root whose only `state` element is nested or in a foreign namespace
- **THEN** the parser SHALL report an invalid composition document

#### Scenario: Repeated or misplaced standard field

- **WHEN** the caller parses a document with two qualified `refresh` children or a qualified `lastactive` after the qualified `refresh`
- **THEN** the parser SHALL report an invalid composition document

#### Scenario: Invalid optional field value

- **WHEN** the caller parses an otherwise conforming document with `lastactive` text `yesterday` or `refresh` text `0`
- **THEN** the parser SHALL report an invalid composition document

### Requirement: Constructed composition result lifetime

A constructed document or typed body SHALL retain its supplied values independently of changes to the caller's inputs for the lifetime of the result. A typed body copied into an independent live destination SHALL remain usable after the source result is released.

#### Scenario: Change the creation input

- **WHEN** the caller constructs a document or body with a media hint and then overwrites the input hint storage
- **THEN** the created result SHALL render the original hint

#### Scenario: Copy a composition body

- **WHEN** the caller copies a composition body into an independent live destination and releases the source result
- **THEN** the copy SHALL retain the registered media type and serialize the original indication

### Requirement: Composition parse result lifetime

Parsed text MAY depend on the input bytes and result storage. Callers MUST keep dependent storage live and backing input stable while using such results. A later serial parse SHALL leave an earlier result readable while its required storage remains live and stable.

#### Scenario: Keep two parsed results live

- **GIVEN** a successfully parsed indication with a present media hint and live, stable backing storage
- **WHEN** the caller parses a second indication with a different hint while keeping the first result and its backing storage live
- **THEN** reading the first result SHALL still expose its original hint

### Requirement: Bounded composition body rendering

When rendering a typed composition body into a caller-supplied destination, the renderer SHALL report failure if the destination cannot hold the document.

#### Scenario: Retry beyond insufficient capacity

- **WHEN** the caller renders a typed composition body into a one-octet destination and then retries with sufficient capacity
- **THEN** the first render SHALL fail
- **AND** the retry SHALL produce a complete document

### Requirement: Composition indication operation boundary

Each construction or parse operation SHALL handle a single indication synchronously. RFC 3994 §§3.2–3.3 assigns the recommended 15-second composer inactivity threshold, the recommended minimum 60-second composer refresh interval, and the 120-second receiver fallback for omitted active refresh to the messaging application.

#### Scenario: Parse without an application session

- **GIVEN** a minimal active indication with no refresh and no messaging session
- **WHEN** the caller parses that indication without supplying a messaging peer or timer
- **THEN** the parse SHALL return active with no refresh as the result of that call
