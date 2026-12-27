# sip-message-requests Specification

## Purpose
Define independent and in-dialog SIP MESSAGE exchanges and their application-controlled delivery, expiry and congestion policy.

## Requirements

### Requirement: Prepare and submit MESSAGE through native request paths

An application SHALL be able to prepare and send a MESSAGE with a supplied Request-URI or an existing dialog. Sending MESSAGE SHALL create no dialog. Normal preparation SHALL omit Contact for MESSAGE and preserve existing dialog identifiers, routing and sequence when a dialog is used.

#### Scenario: Send independent and dialog-associated requests

- **WHEN** an application prepares and sends one independent MESSAGE and one MESSAGE on a confirmed dialog
- **THEN** the independent request SHALL carry its supplied target and MESSAGE CSeq
- **AND** the associated request SHALL use the established identity, route set, target and sequence
- **AND** neither request SHALL create a dialog

### Requirement: Carry application-selected MESSAGE bodies

A MESSAGE SHALL carry the supplied application media type and exact counted bytes or an absent body. A configured handler SHALL be able to inspect its method, target, headers and body. Text, opaque CPIM and the registered composition MIME type SHALL work through the same envelope.

#### Scenario: Transmit a composition indication

- **WHEN** a caller uses a built composition body as the MESSAGE entity
- **THEN** the received request SHALL expose the registered type and exact XML octets

### Requirement: Select and replay application MESSAGE responses

An application handler SHALL be able to claim and respond to MESSAGE using native non-INVITE transactions. It SHALL be able to return bodyless 200 or 202 without Contact, or 415 listing supported types in Accept. Matching retransmissions during final retention SHALL replay the native response without duplicate application delivery.

#### Scenario: Reject media and preserve duplicate behavior

- **WHEN** the application rejects an unknown required type and the matching request repeats
- **THEN** both received responses SHALL be 415 with the configured Accept value
- **AND** the application SHALL receive one delivery

### Requirement: Expose configured MESSAGE support

Applications SHALL be able to advertise MESSAGE in Allow. A core-only endpoint with no handler, registered capability or fallback SHALL neither advertise it nor send an autonomous response to a valid new MESSAGE.

#### Scenario: Compare a bare endpoint and a configured endpoint

- **WHEN** valid new MESSAGE requests arrive at a bare endpoint and at an endpoint with a registered handler
- **THEN** the bare endpoint SHALL leave the request unanswered and the configured handler SHALL be able to respond

### Requirement: Preserve final status and local transaction outcomes

A received MESSAGE final response SHALL be exposed with its wire status. Client expiry without a final SHALL report local 408 with no response. MESSAGE SHALL generate no ACK. A 200 permits application inference of delivery to the destination and a 202 indicates intermediary acceptance. A read receipt requires a separate application signal.

#### Scenario: Distinguish received finals from timeout

- **WHEN** a sender receives 200, 202 or 415 or reaches its local deadline before a final
- **THEN** it SHALL receive the appropriate final response or the local 408 outcome without a received response

### Requirement: Keep MESSAGE validity and pacing at the application boundary

Date and Expires SHALL remain available as ordinary headers. Applications apply content expiry using Date or receipt time with no expiry when Expires is absent. Applications control pending submissions, required same-destination or same-dialog deferral, and suppression of later composing indications to a recipient that refused that media.

#### Scenario: Defer a pending second request

- **WHEN** a second MESSAGE is ready while a native transaction is pending for its destination
- **THEN** the application SHALL be able to defer sending until the first completion

### Requirement: Make exact request length available to MESSAGE send policy

An application SHALL be able to apply its size rule to the entire encoded request before a native write. For an outside-media-session request under RFC 3428 the default ceiling SHALL be 1300 octets. Exceptions depend on application knowledge of all hops or a known route MTU with the full 200-octet margin.

#### Scenario: Measure and veto the actual wire bytes

- **WHEN** an application evaluates otherwise valid encoded requests of 1300 and 1301 octets on an unknown downstream route
- **THEN** its size policy SHALL admit the former and be able to prevent transmission of the latter
