## ADDED Requirements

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
