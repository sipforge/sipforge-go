## ADDED Requirements

### Requirement: Bounded prepared UDP write waiting

Independent prepared UDP sends on a live endpoint registration SHALL allow waiting for the occupied write direction within the configured operation and byte budgets. A waiting send SHALL retain caller ownership until its commit succeeds. Cancellation, pause or retirement before commit SHALL prevent transfer and release reservations. Individual write deadlines SHALL be isolated.

#### Scenario: Submit concurrent datagrams

- **GIVEN** a UDP registration with a write slot occupied by a prepared send and capacity for another prepared send
- **WHEN** an independent caller submits the second prepared datagram
- **THEN** it SHALL wait for the write slot and return its own counted result
- **AND** a submission beyond the configured limits SHALL reject before transfer

#### Scenario: Cancel queued work before acceptance

- **WHEN** a queued write is canceled or the registration is quiesced or closed before its commit
- **THEN** its commit SHALL NOT run and all its reservations SHALL be released
- **AND** cancellation of one write SHALL NOT corrupt the deadline or result of another write
