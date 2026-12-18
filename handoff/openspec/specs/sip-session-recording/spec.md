# sip-session-recording Specification

## Purpose

Specify recording-session signaling between a Session Recording Client (SRC) and a Session Recording Server (SRS), including role identification, full SDP interoperability and metadata delivery. Recording policy and communication-session recording awareness remain application responsibilities under RFC 7866 §§6.1.2, 6.3, and 7.3.

## Requirements

### Requirement: Independent recording dialog

A recording session SHALL use an INVITE dialog between the SRC and SRS separate from the communication session it describes. A persistent recording dialog MAY precede a communication session or continue after one ends (RFC 7866 §§4, 10 and RFC 7865 §6.1.2).

#### Scenario: Keep a persistent recording session available

- **GIVEN** a persistent recording dialog associated with a communication session
- **WHEN** that communication session ends
- **THEN** its end SHALL leave the recording dialog available until independently closed

### Requirement: Recording capability and enablement

The recording verification facility SHALL expose the siprec endpoint capability when explicitly enabled. Integrated recording-session verification and accepted-metadata notifications SHALL apply only in the enabled recording-session profile.

#### Scenario: Enable the verification capability

- **WHEN** the endpoint enables recording verification
- **THEN** its advertised supported option tags SHALL include siprec

#### Scenario: Receive metadata outside the recording profile

- **WHEN** an ordinary dialog receives a body discoverable by the generic metadata utility
- **THEN** discovery alone SHALL leave the dialog unclassified and SHALL NOT raise a recording-session update indication

### Requirement: Recording role markers on the wire

The initiating user agent SHALL supply Require with the siprec option on the initial recording INVITE. The sender of a recording dialog creation or modification message SHALL use its own feature parameter on Contact, when Contact applies, as +sip.src for SRC or +sip.srs for SRS. The bare feature parameter is a Contact header parameter following the URI. The initiator is the From party and the other role is the To party (RFC 7866 §§6.1.1, 6.2 and RFC 3840 §§5–7).

#### Scenario: Send an SRC recording invitation

- **WHEN** the application initiates a recording session as SRC
- **THEN** the initial INVITE SHALL carry Require: siprec and Contact with +sip.src following the bracketed URI
- **AND** the answering SRS Contact SHALL carry +sip.srs

#### Scenario: Send an SRS recording invitation

- **WHEN** the application initiates a recording session as SRS
- **THEN** the initial INVITE SHALL carry Require: siprec and Contact with +sip.srs following the bracketed URI

### Requirement: SRC invitation classification

The SRC-invitation verifier SHALL classify an incoming initial INVITE for recording only when the caller enables recording verification, Require contains the siprec option, and Contact contains +sip.src as a header feature parameter. Option and parameter names SHALL use case-insensitive exact matching. Optional classification with either marker missing SHALL return an unclassified result and leave ordinary INVITE disposition to the caller.

#### Scenario: Recognize both SRC markers

- **WHEN** an enabled verifier receives an initial INVITE with Require containing SIPREC and Contact containing +SIP.SRC after the URI
- **THEN** it SHALL select recording processing for the SRC invitation

#### Scenario: Leave an optional invitation unclassified

- **WHEN** the optionally enabled verifier receives only one SRC marker or recording verification is disabled
- **THEN** it SHALL report no SRC recording classification

### Requirement: Required recording invitation policy

When the enabled SRC-invitation verifier is configured to require recording signaling, it SHALL prepare a 400 response for an unclassified INVITE. A prepared failure response SHALL be returned to the calling application for disposition.

#### Scenario: Require recording signaling on an ordinary invitation

- **WHEN** the configured verifier receives a well-formed ordinary INVITE without recording markers
- **THEN** verification SHALL fail with a prepared 400
- **AND** verification SHALL leave submission of that response to the application

### Requirement: Initial SRC full SDP requirement

A classified initial SRC recording invitation SHALL contain a full SDP offer. The verifier SHALL fail with a prepared 400 when that invitation contains no SDP offer.

#### Scenario: Receive metadata without the required offer

- **WHEN** a classified SRC initial INVITE carries only recording metadata
- **THEN** the verifier SHALL return failure with a prepared 400

### Requirement: Initial offer label verification

Initial SRC offer verification SHALL allow independent strict label policy, disabled by default. When enabled, it SHALL require a media-level label on every offered media section and prepare a 400 if an offered section lacks one.

#### Scenario: Reject a partly labeled offer under strict policy

- **GIVEN** strict label checking is enabled
- **WHEN** one of two offered media sections lacks a label
- **THEN** verification SHALL fail with a prepared 400

#### Scenario: Allow missing label under permissive verification

- **GIVEN** strict label checking is disabled
- **WHEN** an otherwise acceptable initial SRC offer lacks a media label
- **THEN** that missing label SHALL NOT cause verifier rejection

### Requirement: Initial recording metadata verification

Initial SRC verification SHALL allow independent strict metadata policy, disabled by default. Strict metadata verification SHALL prepare a 400 when the classified offer lacks recognized recording metadata. Permissive verification SHALL allow initial metadata to be deferred subject to later delivery in the recording session (RFC 7866 §9.1).

#### Scenario: Choose how to handle a deferred snapshot

- **WHEN** a classified initial INVITE carries an otherwise acceptable full offer with no metadata
- **THEN** permissive verification SHALL allow it and strict metadata verification SHALL fail with a prepared 400

### Requirement: SRC initiated offer and answer

In the SRC-initiated final-response profile the SRC SHALL place its full offer in the initial INVITE and the SRS SHALL return its full answer in a successful response. The SRC SHALL acknowledge according to the INVITE session contract (RFC 7866 §§7.1.1, 9.1).

#### Scenario: Establish a recording session with an SRC offer

- **WHEN** the SRC establishes a recording session with a labeled sendonly offer and the SRS accepts
- **THEN** the initial INVITE SHALL contain the offer and the successful response SHALL contain the SRS answer
- **AND** the SRC SHALL send ACK

### Requirement: SRS initiated offerless exchange

An SRS initiating a recording session SHALL send INVITE without an SDP offer. In the final-response path the SRC SHALL send the full offer in its successful final response and the SRS SHALL send the full answer in ACK (RFC 7866 §§6.2, 7.2, 9.1).

#### Scenario: Establish a recording session from the SRS

- **GIVEN** an application recognizes an incoming INVITE with Require: siprec and +sip.srs on Contact
- **WHEN** the SRC accepts using a final-response offer
- **THEN** its successful response SHALL carry a full offer and MAY include recording metadata
- **AND** the SRS SHALL return the full answer in ACK
- **AND** if the successful response carries metadata, the SRS application SHALL be able to discover it independently of the full offer.

### Requirement: SRS invitation recognition

The receiving SRC application SHALL identify the SRS recording profile only when Require contains siprec and Contact has the +sip.srs feature parameter. Application recognition for SRS invitations is independent of the SRC-invitation verifier (RFC 7866 §§6.1.1, 6.2).

#### Scenario: An SRS invitation lacks one role marker

- **WHEN** an initial INVITE has only one of Require containing siprec or Contact bearing +sip.srs
- **THEN** the SRC application SHALL leave it unclassified as an SRS recording invitation and continue ordinary SIP disposition.

### Requirement: Full SDP interoperability for recording

The supported recording exchanges SHALL accept valid full SDP serialized by Pion SDP and emit full SDP that Pion SDP can parse. Carriage SHALL preserve the applicable address, origin, media section order, codecs, direction and label semantics of the supplied or negotiated description. The interoperability reference is Pion SDP v3.0.20.

#### Scenario: Exchange full descriptions in either initial direction

- **WHEN** a Pion SDP peer participates in the supported SRC-initiated or offerless SRS-initiated exchange
- **THEN** the receiving side SHALL process the peer’s valid full SDP in the applicable offer or answer position
- **AND** Pion SDP SHALL parse the returned full description with the agreed media semantics

#### Scenario: Exchange full descriptions on a recording update

- **GIVEN** an established recording dialog
- **WHEN** a Pion SDP peer sends a supported full SDP offer and recording metadata in UPDATE or re-INVITE
- **THEN** the receiving side SHALL be able to accept the offer and return a Pion-parseable full answer

### Requirement: Explicit zero-media recording SDP

The application-managed recording SDP profile SHALL support a valid full offer and full answer containing no media descriptions. The offer SHALL remain distinguishable from an invitation with no SDP entity (RFC 3264 §§5–6 and RFC 7866 §10).

#### Scenario: Establish a persistent dialog with no current media

- **WHEN** a recording application supplies a full Pion SDP offer with no media sections and the peer accepts in the application-managed profile
- **THEN** the offer SHALL be carried as full SDP and the peer’s answer SHALL be full SDP with no media sections
- **AND** both full bodies SHALL remain parseable by Pion SDP

### Requirement: Recording media direction and position

The SRC SHOULD offer active recording streams as sendonly. A recording SRS accepting a sendonly stream SHALL answer recvonly or inactive. An answer SHALL retain one ordered media section per offered section and use port zero for a rejected section (RFC 7866 §§7.1.1, 7.2, 8.3.1 and RFC 3264 §6).

#### Scenario: Answer a two-section recording offer

- **WHEN** an SRS accepts the first sendonly section and declines the second
- **THEN** the first answer section SHALL be recvonly or inactive
- **AND** the answer SHALL retain the second section in its position with port zero

### Requirement: Recordable stream changes

An SRS-originated offer SHALL NOT add recorded streams. The SRC MAY offer inactive to pause a stream and sendonly to resume it. Either role MAY remove an existing recording stream through an offer with port zero for that section (RFC 7866 §§7.1.1.1, 7.2).

#### Scenario: Modify an existing stream from the SRS

- **WHEN** the SRS prepares an offer to remove an existing stream
- **THEN** it SHALL use port zero for the removed section and SHALL NOT add a new recorded stream

### Requirement: Recording stream label association

The SRC SHALL label each offered recorded stream with a media-level SDP label. Metadata referring to a label SHALL accompany the SDP offer defining that label in the same SIP message. A label in an offer by itself SHALL impose no echo obligation on the answerer (RFC 7866 §§7.1.1, 9.1, RFC 7865 §6.7.1 and RFC 4574 §§4–5).

#### Scenario: Associate distinct media sections with XML streams

- **WHEN** the SRC supplies metadata for two offered recording streams
- **THEN** the SIP message SHALL contain the full offer with each referenced label on its corresponding section
- **AND** the receiver SHALL be able to associate each XML label with that section

### Requirement: Recording metadata media type

The sender SHALL label recording metadata and snapshot requests application/rs-metadata+xml with Content-Disposition recording-session. The receive compatibility profile SHALL recognize the legacy application/rs-metadata spelling. Media-type matching SHALL be case-insensitive (RFC 9806 §§2, 4.1 and RFC 7866 §§9, 11.3).

#### Scenario: Emit and receive recording metadata types

- **WHEN** the sender generates a recording metadata entity
- **THEN** it SHALL use application/rs-metadata+xml and recording-session disposition
- **AND** a receiver operating in the compatibility profile SHALL also recognize application/rs-metadata

### Requirement: Recording multipart composition

A SIP message carrying both a full SDP offer and recording metadata SHALL use multipart/mixed with separate application/sdp and recording metadata parts and their applicable dispositions. SDP MAY use its default session disposition. Reception SHALL support either order of the two parts (RFC 7866 §9.1 and RFC 5621 §§4–5).

#### Scenario: Receive a metadata-first multipart body

- **WHEN** an otherwise acceptable recording message carries the metadata part before the SDP part
- **THEN** the recipient SHALL be able to discover and process both independent parts

### Requirement: Raw recording metadata discovery

A metadata discovery operation SHALL return the counted XML bytes from a recognized body or matching multipart part, or report absence. Recognition in this operation SHALL be based on the media type and remain available if disposition is absent. Discovery SHALL leave XML interpretation, SIP disposition validation and acceptance to the caller.

#### Scenario: Discover XML without a disposition

- **WHEN** the application checks a recognized recording metadata body with no disposition
- **THEN** the discovery operation SHALL expose the original counted XML bytes
- **AND** the result SHALL leave the SIP message’s disposition decision to the caller

### Requirement: Recording metadata document

An SRC metadata document SHALL declare XML encoding and have one recording root in urn:ietf:params:xml:ns:recording:1. The SRS application SHALL accept conforming UTF-8. Optional datamode SHALL be complete or partial, defaulting to complete. Stream metadata SHALL include stream_id and MAY link to a session and media label (RFC 7865 §§5.1, 6.7, 8–9).

#### Scenario: Interpret a baseline with omitted datamode

- **WHEN** the SRS application interprets a conforming recording document without datamode
- **THEN** it SHALL process it as a complete snapshot

### Requirement: Recording metadata identity across sources

Identifiers SHALL remain stable for the objects they represent. The SRS application SHALL permit metadata from different SRCs to refer to the same metadata object using its shared identifier. It SHALL treat conflicting use of one identifier for distinct objects as an application metadata error (RFC 7865 §6.10 and RFC 7866 §9.2).

#### Scenario: Distinguish shared references and conflicting reuse

- **GIVEN** a metadata object with an identity already known to the SRS application
- **WHEN** another SRC refers to that same object using its identity
- **THEN** the SRS SHALL permit that reference
- **AND** it SHALL report a metadata error if the same identity instead names a distinct object.

### Requirement: Distinct recording update without metadata

The recording update verifier SHALL report metadata absence separately from policy failure. A request without recognized metadata SHALL bypass metadata-specific update checks and notifications, including the initial metadata requirement and the update verifier’s label check. Normal SIP and SDP checks still apply.

#### Scenario: Process an SDP-only refresh

- **WHEN** a recording dialog receives an otherwise acceptable re-INVITE with SDP but without recognized metadata
- **THEN** the recording update verifier SHALL report absence without preparing a rejection
- **AND** neither recording metadata callback SHALL run

### Requirement: Recording update verification policy

In an enabled recording dialog the application SHALL be able to verify recognized metadata in UPDATE or re-INVITE before acceptance. For metadata accompanying an SDP offer, configured strict update label verification SHALL prepare a 400 if any offered section lacks a label. A recognized metadata-only update MAY be accepted without an application verifier.

#### Scenario: Check labels on a combined update

- **GIVEN** the verifier is configured for strict update labels
- **WHEN** the request carries metadata and an SDP offer with an unlabeled section
- **THEN** verification SHALL fail with a prepared 400

#### Scenario: Accept recognized XML with the verifier omitted

- **WHEN** a valid metadata-only update is accepted on an enabled recording dialog without a verifier
- **THEN** the application SHALL still be able to receive the accepted metadata notification

### Requirement: Recording update rejection

A failed application verification SHALL use the supplied final response or a 500 fallback if none is supplied. Rejected recording metadata SHALL produce no accepted-metadata notification and SHALL leave the applied metadata and SDP unchanged.

#### Scenario: Reject XML with the application response or fallback

- **WHEN** application verification rejects an UPDATE or re-INVITE carrying recognized metadata
- **THEN** the final response SHALL be the application response if provided, otherwise 500
- **AND** the application SHALL receive no accepted-metadata notification for that request

### Requirement: Accepted metadata-only UPDATE

On accepting a metadata-only UPDATE the recording session SHALL notify the application with the new metadata and request context before submitting a bodyless 200. This acceptance SHALL leave the existing SDP unchanged.

#### Scenario: Apply recording metadata without an SDP change

- **GIVEN** an established recording session with accepted SDP
- **WHEN** the recording session accepts a metadata-only UPDATE
- **THEN** it SHALL report the corresponding XML and request context before the bodyless 200
- **AND** the accepted SDP SHALL remain unchanged

### Requirement: Metadata carried in an offerless re-INVITE

A metadata-only re-INVITE SHALL follow the offerless INVITE contract. The first reliable non-failure response SHALL carry the full offer, with the full answer in PRACK for a reliable provisional response or ACK for a final response. Metadata delivery SHALL follow request acceptance and successful SDP completion (RFC 7866 §9.1, RFC 6337 §2 and RFC 3262 §5).

#### Scenario: Accept recording metadata in a final-response offer exchange

- **GIVEN** an established recording dialog
- **WHEN** a re-INVITE carries recording metadata and no SDP, and the receiver accepts using a final-response offer
- **THEN** the successful final response SHALL carry a full offer and ACK SHALL carry the answer
- **AND** metadata acceptance SHALL be reported after successful SDP completion.

#### Scenario: Accept recording metadata in a reliable provisional offer exchange

- **GIVEN** a metadata-only re-INVITE on an established recording dialog where reliable provisional negotiation applies
- **WHEN** the receiver accepts using a full offer in reliable 183 and receives the full answer in PRACK
- **THEN** the reliable provisional exchange SHALL complete offer and answer
- **AND** successful final response and ACK SHALL require no further SDP for that exchange
- **AND** metadata acceptance SHALL be reported only after acceptance and successful offer and answer completion.

### Requirement: Accepted combined recording update

A recording metadata indication accompanying an SDP offer SHALL be delivered only upon successful offer and answer completion. The applicable remote SDP SHALL already be current at delivery. The accepted notification MAY omit request context.

#### Scenario: Notify after accepting a combined update

- **WHEN** an UPDATE or re-INVITE with metadata and a new recording offer successfully completes offer and answer
- **THEN** the application SHALL be able to observe the new metadata with the corresponding active remote SDP

#### Scenario: Suppress metadata when the offer fails

- **WHEN** a request carries recognized metadata but its associated SDP exchange fails
- **THEN** the failed request SHALL produce no accepted recording metadata notification

### Requirement: Recording metadata notification lifetime

Accepted XML SHALL be available during the callback as transient data. Retention and prior accepted metadata SHALL be application-owned.

#### Scenario: Retain metadata across updates

- **WHEN** the application wants to compare successive accepted notifications
- **THEN** it SHALL be able to retain its own copy of the earlier callback’s bytes
- **AND** it SHALL rely on its own copy for prior metadata

### Requirement: Recording update retransmission

A retransmission matching an already answered transaction SHALL reuse the SIP transaction disposition without rerunning recording metadata verification or delivering another accepted indication.

#### Scenario: Receive a duplicate metadata UPDATE

- **GIVEN** a metadata UPDATE was already verified and answered
- **WHEN** a retransmission matches the same transaction
- **THEN** the transaction SHALL replay the applicable response
- **AND** the recording callbacks SHALL NOT run again

### Requirement: Recording snapshot baseline and partial changes

The SRC application SHALL provide metadata in the recording session and SHOULD send a complete snapshot in the initial invitation or as soon as the information is available. The SRC SHALL send a complete baseline before partial updates. The SRS application SHALL apply partial updates against the established sequence since that baseline (RFC 7865 §§5, 8.2 and RFC 7866 §§9.1–9.2).

#### Scenario: Apply a partial update after initial deferral

- **GIVEN** recording metadata was deferred at establishment
- **WHEN** information becomes available and then changes
- **THEN** the SRC application SHALL provide a complete snapshot before a partial change against that baseline

### Requirement: SRS snapshot request

An SRS application explicitly requesting a complete snapshot SHALL use an in-dialog UPDATE request with no SDP and a recording metadata entity whose root is requestsnapshot in the recording namespace. A requestreason child MAY be supplied. The snapshot request SHALL receive its own SIP transaction disposition (RFC 7865 §7 and RFC 7866 §9.2).

#### Scenario: Request recovery of recording metadata

- **WHEN** the SRS application requests a complete snapshot after losing its baseline
- **THEN** it SHALL send a metadata-only UPDATE containing the snapshot request XML
- **AND** the SRS SHALL receive the transaction response independently of the snapshot

### Requirement: SRC snapshot response transaction

On receiving an accepted snapshot request, the SRC application SHALL initiate delivery of a full snapshot immediately in a separate INVITE or UPDATE in the recording dialog, subject to normal offer and answer sequencing. Subsequent partial updates SHALL use the new snapshot as their baseline. Acceptance of the request alone SHALL NOT generate a snapshot (RFC 7866 §9.2).

#### Scenario: Send the restored snapshot independently

- **GIVEN** an SRS snapshot request was acknowledged
- **WHEN** the SRC application supplies a complete snapshot
- **THEN** the snapshot SHALL be sent in a separate transaction in the same dialog
- **AND** a subsequent partial change SHALL be based on that new snapshot

### Requirement: Recording extension and body failures

Recording dialog signaling SHALL use the shared SIP error contracts. An unsupported required siprec option SHALL yield 420 with siprec listed in Unsupported. An unsupported required MIME entity normally yields 415. An unacceptable offer normally yields 488, independently of metadata discovery or policy (RFC 3261 §§8.2.2.3, 13.3.1.3 and RFC 5621 §8.4).

#### Scenario: Require an unavailable recording extension

- **WHEN** a receiver lacking siprec receives an initial INVITE with Require: siprec
- **THEN** it SHALL return 420 and list siprec in Unsupported

### Requirement: Recording signaling protection

A conforming SIPREC deployment SHALL support TLS 1.2 and mutual TLS authentication for the recording signaling through existing secure SIP transport capabilities. The deployment SHALL apply protection at least as strong as for the communication session and its policy determines when mutual authentication is used (RFC 7866 §12).

#### Scenario: Select protection for a recording dialog

- **GIVEN** the communication session uses protected SIP signaling and policy requires mutual authentication for its recording dialog
- **WHEN** the SRC and SRS establish the recording dialog
- **THEN** the recording signaling SHALL use protection at least as strong and authenticate both peers using the secure transport contract
