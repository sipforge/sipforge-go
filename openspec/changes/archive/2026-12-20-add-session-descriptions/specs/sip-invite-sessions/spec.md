## Purpose

Define the SIP INVITE session entity and full SDP boundary used by the offer and answer state machines.

## ADDED Requirements

### Requirement: Session entity selection

An INVITE session entity inspector SHALL accept an unambiguous full application/sdp description in a plain body or multipart/mixed. An absent Content-Disposition SHALL select session for application/sdp. An explicitly unrelated disposition or a non-SDP part SHALL NOT supply the session description.

#### Scenario: Select a session part after unrelated content

- **GIVEN** a serialized mixed INVITE entity has an unrelated optional part before its only application/sdp session part
- **WHEN** the received entity is inspected
- **THEN** the complete second part SHALL supply the description

#### Scenario: Preserve selection with a SIP disposition extension

- **WHEN** an eligible SDP entity declares session disposition with a bare generic parameter
- **THEN** that parameter SHALL leave the entity eligible

### Requirement: Outgoing session entity construction

The session body helper SHALL encode the supplied full description as application/sdp. The mixed helper SHALL place that body first in an appendable multipart/mixed container.

#### Scenario: Append unrelated content after SDP

- **WHEN** an application builds a mixed session entity and appends an unrelated MIME part
- **THEN** the serialized SIP body SHALL expose the complete SDP first and the added part afterward

### Requirement: Session description inspection outcomes

Inspection SHALL distinguish absence, invalid or ambiguous session SDP, and a valid independently owned description. Absence SHALL allow the content of an otherwise valid offerless INVITE to be inspected successfully. Malformed or ambiguous descriptions SHALL report an error and yield no description.

#### Scenario: Distinguish absence from malformed or ambiguous SDP

- **WHEN** the inspector reads an entity with only unrelated optional content, an entity with malformed session SDP, and an entity with two eligible SDP parts
- **THEN** the first SHALL report absence and the others SHALL report a description error

#### Scenario: Distinguish an empty typed entity from a full description without media

- **WHEN** an entity explicitly identifies a zero-length application/sdp session body or carries a valid full description with zero media sections
- **THEN** the zero-length entity SHALL report invalid SDP
- **AND** the full description SHALL be returned as present

#### Scenario: Reject malformed full SDP fields

- **WHEN** a selected body or outbound description contains invalid mandatory timing, an invalid attribute field or a malformed media format
- **THEN** the operation SHALL report invalid SDP
