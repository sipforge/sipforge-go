## ADDED Requirements

### Requirement: Sequence typed package acceptance with the NOTIFY outcome

The subscriber SHALL allow an owned immutable package snapshot to be committed with the successful final response write for a current NOTIFY. Publication SHALL precede the resulting state callback and SHALL be absent on failed responses or discarded work. Configured usage headers SHALL follow prepared and automatic SUBSCRIBE. An opt-in request preference SHALL remain independent of shorter grants.

#### Scenario: Publish package state before the resulting state callback

- **WHEN** a matched NOTIFY is accepted and a package supplied a snapshot
- **THEN** a resulting state callback SHALL observe the committed package state

### Requirement: Bind package NOTIFY content to accepted media and application policy

A notifier SHALL support an optional package media selector and content builder outside its state lock. An accepted SUBSCRIBE SHALL publish its selected representation at the native successful write boundary. A declined positive media offer SHALL preserve the previous accepted representation. A configured refresh callback MAY take ownership of its confirmation. Automatic confirmation and timeout SHALL use the native event lanes.

#### Scenario: Construct configured content for an accepted refresh

- **WHEN** the successful refresh response is written and the package uses automatic confirmation
- **THEN** its content builder SHALL receive the accepted representation
- **AND** the resulting draft SHALL be delivered through the existing notification sequence
