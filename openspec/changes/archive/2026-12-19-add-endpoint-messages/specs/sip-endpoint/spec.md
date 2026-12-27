## ADDED Requirements

### Requirement: Owned request preparation

An endpoint SHALL prepare an unsent request from typed or counted text inputs with independent storage. It SHALL preserve supplied identity and Contact parameters, generate missing request identifiers and add a blank Via and default Max-Forwards. Supplied body text SHALL be owned and counted as text/plain. Invalid targets and headers SHALL fail with distinguishable errors.

#### Scenario: Prepare two independent requests (handoff sip-endpoint 23–27)

- **WHEN** a caller prepares complete requests from typed or text inputs and reuses the input storage
- **THEN** the prepared values SHALL retain the expected headers, tags, body bytes and target
- **AND** independently generated identity values SHALL be nonempty and distinct as specified
- **AND** invalid target or address syntax SHALL yield no prepared request

### Requirement: Owned response preparation and stable To tags

A response SHALL own its supplied status and reason or the default reason. It SHALL independently copy the received request's From, To, Call-ID, CSeq, Via and Record-Route rows, preserving list order. It SHALL retain an existing To tag, leave an untagged 100 response untagged and use a consistent generated tag for equivalent untagged requests in the supported ordinary response case.

#### Scenario: Prepare a response and reuse receive storage (handoff sip-endpoint 28–29)

- **WHEN** a caller prepares a response from a received request with repeated routing fields
- **THEN** the response SHALL retain the status, reason and copied fields after the receive storage is reused
- **AND** equivalent request identities SHALL produce the same generated To tag for ordinary responses

### Requirement: Prepared message reference and read-only input

Successful preparation SHALL grant one owned reference to an editable unsent message. Retaining SHALL return another handle to the same storage. Releasing a handle SHALL retire its share, and final release SHALL release the message storage. Enabled reference diagnostics SHALL keep double-release detection effective under a full record budget. Borrowed received messages used for response preparation SHALL reject edits through their concrete pointer and permit editable independent clones.

#### Scenario: Retain and release a prepared message independently (handoff sip-endpoint 25, 28 and ADR 0001)

- **WHEN** a caller retains a prepared send and releases its original handle
- **THEN** the retained handle SHALL still expose the prepared message until released
- **AND** diagnostics SHALL detect a repeated release without decrementing a second time
