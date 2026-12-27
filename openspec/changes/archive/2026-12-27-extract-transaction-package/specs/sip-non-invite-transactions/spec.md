## ADDED Requirements

### Requirement: Live transaction ownership in the Go package

The Go endpoint SHALL use the transaction package as the owner of the
live transaction index, phase, serialized work selection and protocol
deadline decisions. Endpoint transport, callbacks and resource lifetime
SHALL be composed through the existing endpoint admission boundary.

#### Scenario: An endpoint dispatches live traffic

- **WHEN** endpoint traffic matches a registered INVITE or non-INVITE transaction
- **THEN** the transaction SHALL use its domain-owned record and event lane for the match and ordered delivery
- **AND** timer expiry, pending completions and retirement SHALL preserve the accepted protocol and callback ordering
