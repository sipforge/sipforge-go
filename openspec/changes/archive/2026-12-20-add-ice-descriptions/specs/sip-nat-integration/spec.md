## ADDED Requirements

### Requirement: Carry full ICE media descriptions

The SIP-facing INVITE usage SHALL accept and emit full Pion-readable SDP in either role. The full description SHALL preserve ICE candidate values and order, credentials, options, media IDs, endpoints and RTCP multiplexing. A partial candidate list SHALL retain its explicit completion state.

#### Scenario: Carry external candidate data on an offered or delayed exchange

- **WHEN** peers exchange full Pion SDP containing host, server-reflexive or relay candidates and an optional completion marker
- **THEN** the observed SDP on both sides SHALL preserve candidate attributes, media fields and completion status

### Requirement: Project effective ICE per media section

The full SDP ICE profile SHALL resolve each credential using its media-level value when present and the session-level default otherwise. An enabled ICE section SHALL require both effective credentials. Candidate inspection SHALL expose an owned ordered snapshot. An explicit session-level completion property SHALL apply to all participating media.

#### Scenario: Override credentials for one section

- **WHEN** a caller inspects a description with default credentials and a media override
- **THEN** each section SHALL expose its own effective pair, including any independently inherited credential

### Requirement: Apply ICE answer fallback independently

The media profile SHALL omit ICE-only attributes when preparing an answer to a non-ICE offer. An answer without ICE SHALL end ICE use for the exchange. An explicit media mismatch SHALL disable ICE on its section and preserve other negotiated sections. The input descriptions SHALL retain their original contents.

#### Scenario: Accept with fallback

- **WHEN** the application prepares a full answer to an offer with no ICE or receives an answer with an explicit mismatch
- **THEN** the prepared answer SHALL use ordinary media fields and the applicable mismatched section SHALL have no enabled ICE

### Requirement: Compare effective full SDP generations

The profile SHALL compare retained ICE streams between full descriptions from the same sender. Moving the same effective credentials between scopes SHALL preserve the generation. Restarting an active stream SHALL require both effective credentials to change.

#### Scenario: Change one stream while moving scope on another

- **WHEN** one retained stream changes both effective credentials and another moves its existing pair to a different scope
- **THEN** only the stream with the changed pair SHALL start a new generation
