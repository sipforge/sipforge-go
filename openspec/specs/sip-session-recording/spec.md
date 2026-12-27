# sip-session-recording Specification

## Purpose
Define independently established SIP recording dialogs, including invitation verification, full SDP interoperability and metadata carriage.

## Requirements

### Requirement: Establish a separate recording dialog

The SRC and SRS SHALL exchange recording signaling on an INVITE dialog independent of the communication session. The recording dialog SHALL be able to remain open after that communication session ends.

#### Scenario: Retain the recording dialog across a communication call end

- **WHEN** an application ends the communication call associated with an active recording dialog
- **THEN** the recording dialog SHALL remain available for independent use or termination

### Requirement: Enable recording verification and identify the initiating role

Explicit recording verification enablement SHALL advertise siprec. A recording initial INVITE SHALL require siprec and mark Contact with its sender's bare +sip.src or +sip.srs header parameter. Recognition SHALL match both markers exactly under ASCII case folding and apply only to an initial INVITE. Generic metadata discovery SHALL remain independent.

#### Scenario: Classify a recording invitation with both markers

- **WHEN** the initial INVITE supplies Require: SIPREC and Contact with +SIP.SRC following its URI
- **THEN** the enabled SRC verifier SHALL classify the first party as SRC

#### Scenario: Recognize an invitation initiated by SRS

- **WHEN** the initial INVITE supplies siprec and +sip.srs
- **THEN** an application SHALL be able to recognize SRS independently of SRC verification

### Requirement: Apply independent SRC invitation verification policies

An unclassified optional invitation SHALL remain available for ordinary SIP disposition. Required recording signaling or a classified SRC request missing full SDP SHALL yield a prepared 400. Strict label and strict metadata checks SHALL be independent and off by default. When enabled, a missing required label or metadata SHALL yield a prepared 400. The application owns the prepared response and its disposition.

#### Scenario: Reject an initial SRC request with missing strict metadata

- **WHEN** a recognized SRC request supplies an offer but no recognized metadata and strict metadata checking is enabled
- **THEN** the verifier SHALL return a prepared 400 without sending it

### Requirement: Complete initial offer and answer for both recording roles

The initiating SRC SHALL carry an SDP offer in INVITE and receive its answer in the successful final response. The initiating SRS SHALL send an offerless INVITE and answer the SRC's final-response SDP offer in ACK. A creation or modification message SHALL use the sender's own feature marker when Contact applies.

#### Scenario: Accept an offerless SRS invitation

- **WHEN** an SRC responds successfully to an offerless recording invitation with a full offer and optional metadata
- **THEN** the SRS SHALL be able to discover the metadata independently and send the full answer in ACK

#### Scenario: Withhold a transport edit that invalidates recording signaling

- **WHEN** a transmit hook removes a required recording marker or changes the staged recording metadata
- **THEN** the sender SHALL withhold the resulting message from the wire

### Requirement: Preserve full recording descriptions and ordered streams

Recording exchanges SHALL support the full supplied SDP, including a zero-media document distinct from no entity. The SRS answer SHALL preserve section order and have recvonly or inactive direction for an accepted sendonly stream. A rejected or removed stream SHALL use port zero. SRS offers SHALL preserve the existing stream positions and SHALL NOT add recorded streams. SRC offers SHALL support pause and resume through stream direction.

#### Scenario: Answer a recording offer with one rejected section

- **WHEN** an SRS accepts one sendonly stream and rejects another
- **THEN** the full answer SHALL keep both ordered sections and use port zero for the rejected section

### Requirement: Associate recording labels with the supplied offer

An SRC offer SHALL mark its offered recording streams with media-level labels. Recording metadata referring to a label SHALL accompany that offer in the same SIP message. A label SHALL NOT impose an echo obligation on the answerer.

#### Scenario: Resolve two distinct stream labels

- **WHEN** metadata names labels for two recording streams
- **THEN** the receiver SHALL be able to associate each label with its offered media section

### Requirement: Carry and discover recording metadata independently

The sender SHALL use application/rs-metadata+xml and the recording-session disposition. With both SDP and metadata it SHALL use multipart/mixed. A receiver SHALL support either order. The explicit compatibility profile SHALL recognize the legacy application/rs-metadata type. Raw discovery SHALL match recognized types case-insensitively and return counted metadata independently of disposition or XML validation.

#### Scenario: Discover metadata without disposition

- **WHEN** an application inspects a recognized metadata part without disposition
- **THEN** discovery SHALL return its counted XML bytes for application disposition and interpretation

### Requirement: Support mutual TLS for recording signaling

The recording profile SHALL support TLS 1.2 with mutual authentication through the secure SIP transport policy. The application SHALL select protection at least as strong as for the communication session.

#### Scenario: Establish a recording dialog with application-selected mutual TLS

- **WHEN** the application requires authenticated TLS in both directions
- **THEN** the recording exchange SHALL use the existing certificate and transport verification contract

### Requirement: Read recording metadata and leave identity to the application

Recording metadata SHALL support the qualified recording root, an explicit UTF-8 declaration, complete or partial mode and stream identifiers with optional session and label associations. Omitted mode SHALL mean complete. Callers SHALL retain prior metadata and apply shared identity and baseline rules.

#### Scenario: Interpret a document with omitted mode

- **WHEN** an application parses a recording document with no mode element
- **THEN** its mode SHALL be complete and its supplied stream associations SHALL be accessible

### Requirement: Verify recognized metadata independently of SDP-only refreshes

An enabled recording dialog SHALL distinguish absent metadata from failed policy. Metadata absence SHALL bypass metadata callbacks and label policy. A strict update verifier SHALL prepare 400 for unlabeled offered sections accompanying metadata. Recognized metadata can be accepted without an application verifier. Failed verification SHALL use the supplied rejection or 500. Failure SHALL leave active SDP and applied metadata intact.

#### Scenario: Handle an SDP-only refresh

- **WHEN** an otherwise acceptable recording re-INVITE has no recognized metadata
- **THEN** the request SHALL follow normal SDP processing without a metadata-specific refusal or callback

#### Scenario: Return an application rejection

- **WHEN** the verifier declines recognized metadata and supplies a final refusal
- **THEN** the native transaction SHALL use that refusal and deliver no accepted notification

### Requirement: Notify before a bodyless metadata UPDATE success

The recording session SHALL report accepted metadata-only UPDATE with its XML and request context before submitting a bodyless 200. This acceptance SHALL preserve active SDP.

#### Scenario: Apply metadata independently of SDP

- **WHEN** a metadata-only UPDATE is accepted
- **THEN** the application SHALL receive the metadata before the bodyless 200 and SHALL observe unchanged SDP

### Requirement: Notify only after accepted recording offer and answer

For a combined UPDATE or re-INVITE, accepted metadata SHALL be delivered only after successful offer and answer with the new remote SDP current. A metadata-only re-INVITE SHALL negotiate its offer in a successful response and answer in ACK, or use a reliable provisional response and answer in PRACK. The reliable provisional path SHALL permit a bodyless final and ACK. Metadata SHALL follow final acceptance and completed offer and answer.

#### Scenario: Use a reliable provisional SDP exchange

- **WHEN** a metadata-only re-INVITE supplies SDP in a reliable provisional response and completes SDP in PRACK
- **THEN** final acceptance and completed offer and answer SHALL precede the accepted metadata notification

### Requirement: Preserve callback lifetime and native duplicate behavior

Accepted metadata SHALL be transient data during its callback. The application SHALL copy any retained data. A matching retransmission SHALL use the existing SIP transaction disposition without rerunning verification or accepted notification.

#### Scenario: Receive a duplicate metadata update

- **WHEN** a retransmission matches an already answered recording request
- **THEN** the response SHALL be replayed and no recording callback SHALL repeat

### Requirement: Request and deliver a complete recording snapshot in separate transactions

An SRS snapshot request SHALL be a metadata-only UPDATE with a qualified requestsnapshot root and an optional requestreason. The request SHALL receive its own transaction disposition. The application SHALL supply the complete snapshot in a separate recording INVITE or UPDATE and use it as the baseline for subsequent partial updates.

#### Scenario: Restore recording metadata after a snapshot request

- **WHEN** the SRS sends a snapshot request and it is accepted
- **THEN** acceptance SHALL complete that transaction independently of the subsequent application-supplied snapshot

### Requirement: Retain shared SIP failure statuses

An unsupported required siprec option SHALL yield 420 with siprec in Unsupported. An unsupported required MIME entity SHALL use 415 unless another shared SIP error applies. An unacceptable SDP offer SHALL use 488 independently of metadata discovery or policy.

#### Scenario: Unsupported required recording extension

- **WHEN** a receiver lacking siprec receives an initial INVITE that requires it
- **THEN** the receiver SHALL issue 420 and list siprec in Unsupported
