## ADDED Requirements

### Requirement: Standalone transaction key and timer policy

The Go transaction package SHALL derive comparable wire keys and validate
timer profiles without an endpoint. Endpoint transactions SHALL use
the same policy for matching and for timer snapshots.

#### Scenario: Match the normalized server identity

- **WHEN** a caller supplies a typed top Via and a method for a server transaction
- **THEN** the key SHALL preserve method distinctions and canonicalize the branch, sent-by host and effective port using the accepted matching rules

#### Scenario: Update a timer profile

- **WHEN** a caller applies a partial timer configuration
- **THEN** omitted durations SHALL retain their previous values and invalid values SHALL be rejected
