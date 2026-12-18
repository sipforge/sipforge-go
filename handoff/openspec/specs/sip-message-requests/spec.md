# sip-message-requests Specification

## Purpose

Define how applications prepare, send, receive and answer SIP MESSAGE requests through the generic SIP stack and how they interpret the resulting exchange.

## Requirements

### Requirement: Independent MESSAGE preparation and submission

The application SHALL be able to prepare an out-of-dialog request with method `MESSAGE` and a supplied Request-URI through `sip-endpoint` and submit it through `sip-non-invite-transactions`.

#### Scenario: Send an independent request

- **WHEN** the application prepares a generic MESSAGE for a SIP URI and submits the request through the ordinary non-INVITE client path
- **THEN** the transmitted start line SHALL contain `MESSAGE` and the supplied Request-URI in the direct-routing profile
- **AND** CSeq SHALL identify MESSAGE

### Requirement: MESSAGE request Contact

Under RFC 3428 §4, the sending application MUST omit Contact from a MESSAGE request.

#### Scenario: Omit Contact in the generic request

- **WHEN** the application sends an out-of-dialog MESSAGE prepared through the generic request constructor with no Contact supplied
- **THEN** the transmitted request SHALL contain no Contact

### Requirement: MESSAGE dialog association

MESSAGE SHALL create no dialog. The application SHALL be able to associate MESSAGE with an existing dialog using the ordinary request preparation and submission in `sip-dialogs`, as permitted by RFC 3428 §4.

#### Scenario: An independent exchange completes

- **WHEN** an independent MESSAGE receives a matching 200 with a To tag
- **THEN** no dialog SHALL be created for the request or the response

#### Scenario: Use a confirmed dialog

- **WHEN** the application prepares and sends MESSAGE using an existing confirmed dialog
- **THEN** the request SHALL use that dialog's Call-ID, tags, current target, routes and sequence handling
- **AND** no new dialog SHALL be created

### Requirement: MESSAGE body carriage

The stack SHALL carry application-selected body octets, media type and octet count through the generic envelope contract in `sip-message-envelope`. A MESSAGE body MAY be absent under RFC 3428 §§4 and 7.

#### Scenario: Carry plain text

- **WHEN** the application sends MESSAGE with a counted `text/plain` body
- **THEN** the transmitted Content-Type and Content-Length SHALL describe the supplied octets
- **AND** the receiving application handler SHALL see the media type, octet count and content

#### Scenario: Receive CPIM as opaque content

- **WHEN** a configured application handler receives MESSAGE with a `message/cpim` body
- **THEN** the handler SHALL receive the supplied CPIM octets, media type and count and SHALL be able to choose its final response

#### Scenario: Carry an is-composing body

- **WHEN** the application attaches an `application/im-iscomposing+xml` body from `sip-message-composition` to MESSAGE and sends it
- **THEN** the transmitted MIME information and body SHALL carry that type and the generated document octets

#### Scenario: Send and receive a bodyless request

- **WHEN** the application sends MESSAGE without a body to a configured peer handler
- **THEN** the wire request SHALL carry zero body octets and the handler SHALL receive a request with no body

### Requirement: Application MESSAGE handling

A registered application receive hook SHALL be able to inspect a valid MESSAGE using the dispatch contract in `sip-endpoint`, claim it, and submit an application-selected final response through `sip-non-invite-transactions`.

#### Scenario: Select a response in a local recipient profile

- **WHEN** a registered application hook claims a new plain-text MESSAGE and selects 200
- **THEN** it SHALL have access to the request method, target, headers and body
- **AND** the stateful response SHALL carry the selected 200 with the request's Call-ID and CSeq

#### Scenario: Select a response in a CPIM relay profile

- **WHEN** a registered hook claims a new MESSAGE carrying CPIM and selects 202
- **THEN** the stateful response SHALL carry the selected 202 with the request's Call-ID and CSeq

### Requirement: Application response for unsupported media

A MESSAGE UAS that rejects a required body media type MUST send 415 with Accept listing the understood media types under RFC 3261 §8.2.3. The application SHALL be able to send that response through the ordinary stateful responder.

#### Scenario: Reject an unsupported type in a plain-text profile

- **GIVEN** a MESSAGE handler that accepts only `text/plain`
- **WHEN** the handler rejects a MESSAGE with an unsupported required media type
- **THEN** the peer SHALL receive 415 with an Accept field listing `text/plain`

### Requirement: Successful MESSAGE response metadata

A 2xx response to MESSAGE MUST omit Contact and contain zero body octets under RFC 3428 §7.

#### Scenario: Inspect successful responses

- **WHEN** the application prepares a 200 or 202 from a received MESSAGE carrying a body and sends it without adding a body or Contact
- **THEN** the peer SHALL receive the selected status without Contact and with zero body octets

### Requirement: MESSAGE retransmission handling

A matching retransmission during the retained final response interval SHALL follow `sip-non-invite-transactions` and SHALL NOT trigger duplicate application delivery.

#### Scenario: A matching request repeats after a final

- **WHEN** a peer retransmits a MESSAGE that matches the server transaction while the final response is retained
- **THEN** the peer SHALL receive the retained response and the application handler SHALL receive no further delivery for the retransmission

### Requirement: MESSAGE capability advertisement

An application SHALL be able to register `MESSAGE` in the endpoint's Allow capability under `sip-endpoint`.

#### Scenario: Advertise configured support

- **WHEN** the application registers `MESSAGE` in Allow
- **THEN** an Allow membership query for `MESSAGE` SHALL report support

### Requirement: Core-only MESSAGE profile

A core-only endpoint with no MESSAGE handler, capability registration or fallback response policy SHALL expose no initial MESSAGE support in Allow and SHALL send no autonomous response to a valid new MESSAGE in that profile.

#### Scenario: Send to the core-only endpoint

- **GIVEN** a core-only endpoint in that configuration
- **WHEN** a peer sends a valid new MESSAGE and the endpoint processes it
- **THEN** Allow membership for MESSAGE SHALL be false and the peer SHALL receive no SIP response from the endpoint for that request

### Requirement: MESSAGE client outcomes

The MESSAGE client SHALL expose a received final response with its wire status through `sip-non-invite-transactions`. Expiry before a final SHALL produce local status 408 without a received final. MESSAGE SHALL generate no SIP ACK.

#### Scenario: Preserve the received final status

- **WHEN** matching responses of 200, 202 and 415 are received in separate MESSAGE transactions
- **THEN** each transaction SHALL expose the corresponding received response with its original status
- **AND** the client SHALL send no SIP ACK in any of the three exchanges

#### Scenario: Report local timer expiry

- **WHEN** a submitted MESSAGE reaches its client transaction deadline without any received response
- **THEN** the outcome SHALL be a local timeout with status 408 and no received response
- **AND** the client SHALL send no SIP ACK

### Requirement: MESSAGE delivery status interpretation

Under RFC 3428 §§4 and 7, a client application MAY treat received 200 as delivery to the final destination and MUST NOT treat it as a read receipt. The application MUST NOT infer final-destination delivery from a 202, which signals intermediary acceptance.

#### Scenario: Distinguish acceptance from destination delivery

- **WHEN** the application interprets a received 200 in one exchange and a received 202 in another
- **THEN** it MAY infer final-destination delivery from the 200 and SHALL infer no read receipt
- **AND** it SHALL interpret the 202 as intermediary acceptance without end-to-end delivery confirmation

### Requirement: MESSAGE validity headers

The application SHALL be able to supply and inspect Date and Expires as ordinary MESSAGE headers. A sender using a nonzero Expires value SHOULD include the send time in Date under RFC 3428 §4.

#### Scenario: Pass explicit validity metadata

- **WHEN** a sender supplies Date and Expires on MESSAGE
- **THEN** the receiving handler SHALL be able to inspect both values

### Requirement: Application interpretation of MESSAGE expiry

Under RFC 3428 §7, content without Expires SHALL have no expiry. With Expires, the receiving application SHOULD calculate expiry by adding the indicated seconds to Date when supplied, or to receipt time otherwise. The handling of expired content follows application policy.

#### Scenario: Use Date as the expiry base

- **WHEN** a request with `Expires: 60` is received 30 seconds after its Date
- **THEN** the request SHOULD have 30 seconds of content validity remaining at receipt

#### Scenario: Use receipt time in the absence of Date

- **WHEN** a request with `Expires: 60` arrives without Date
- **THEN** the request SHOULD have 60 seconds of content validity from receipt

#### Scenario: Omit Expires

- **WHEN** a MESSAGE arrives without Expires
- **THEN** the content SHALL have no expiry under this rule

### Requirement: Application control of pending MESSAGE transactions

Under RFC 3428 §8, a sender MUST defer a new out-of-dialog MESSAGE to the same Request-URI while the previous transaction is pending. Within one dialog, the sender MUST defer another MESSAGE while one is pending unless every hop is known to use congestion-controlled transport. It SHOULD avoid overlap even with that knowledge. The application controls submission timing.

#### Scenario: Serialize submissions to one URI

- **GIVEN** a pending out-of-dialog MESSAGE and a second intended for the same Request-URI
- **WHEN** the application decides when to submit the second MESSAGE
- **THEN** it SHALL defer submission until the previous transaction ceases to be pending

#### Scenario: Defer a second MESSAGE on an existing dialog

- **GIVEN** a MESSAGE is pending on an existing dialog and a route hop has unknown congestion-control support
- **WHEN** the application has a second MESSAGE ready for that dialog
- **THEN** it SHALL defer the second until the first transaction ceases to be pending

### Requirement: Application control of MESSAGE request size

Under RFC 3428 §8, outside a media session the sender MUST limit the entire serialized MESSAGE to 1300 octets unless it positively knows either that every hop avoids congestion-unsafe links or that the request is at least 200 octets smaller than the lowest MTU along the route to the UAS. The application applies this rule when deciding whether to submit the request.

#### Scenario: Check an unknown downstream route

- **GIVEN** a MESSAGE outside a media session and knowledge only that the first hop uses a congestion-controlled transport
- **WHEN** the application evaluates complete requests of 1300 and 1301 octets
- **THEN** 1300 SHALL be within the size limit and 1301 SHALL exceed it
- **AND** the count SHALL include the start line, headers, header separator and body

#### Scenario: Verify congestion safety at every hop

- **WHEN** a MESSAGE outside a media session exceeds 1300 octets and the sender positively knows every hop avoids congestion-unsafe links
- **THEN** this size rule SHALL permit the request

#### Scenario: Verify minimum MTU across the route

- **GIVEN** a MESSAGE outside a media session whose minimum route MTU to the UAS is positively known to be 1501 octets
- **WHEN** the application evaluates a complete request of 1301 octets
- **THEN** this size rule SHALL permit the request at the 200-octet margin

### Requirement: Composition status rejection

A page-mode messaging application receiving 415 for a MESSAGE carrying is-composing SHALL stop sending composition indications to that recipient under RFC 3994 §4. The common request transaction SHALL still expose the peer's final response to the application.

#### Scenario: Receive 415 for a composition indication

- **GIVEN** a recipient returned 415 for a sent is-composing indication
- **WHEN** the sender later records activity that would normally trigger a composition indication
- **THEN** it SHALL send no further composition indications to that recipient.
