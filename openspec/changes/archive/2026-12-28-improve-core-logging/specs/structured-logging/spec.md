# Spec Delta

## ADDED Requirements

### Requirement: Gate Debug preparation at the owning boundary

The owner SHALL check the configured level before preparing Debug-only snapshots or computing diagnostic values. Direct emission SHALL check backend eligibility before constructing fields. Deferred events SHALL check backend eligibility and build fields only after releasing shared locks and protocol ownership. Mixed-severity decisions SHALL preserve eligible higher-severity events and their trace context.

#### Scenario: Suppress Debug at admission

- **WHEN** logging is disabled or the minimum level exceeds Debug
- **THEN** the owner SHALL skip Debug-only snapshots, formatting and field construction

#### Scenario: Defer a sink decision

- **WHEN** a transaction permits Debug and the sink filters it
- **THEN** the backend SHALL be consulted outside the lane and no event fields SHALL be built for the rejected record

### Requirement: Identify core diagnostic decisions

Core diagnostics SHALL identify transport refusals and failures, stateless send decisions, transaction state changes, actionable timer expirations, retransmission, duplicate suppression and dialog creation and state changes. Each decision SHALL have one owning boundary and follow ADR 0003 severity and privacy rules.

#### Scenario: Handle repeated traffic

- **WHEN** Debug is enabled and a server transaction absorbs a repeated request or postpones its replay
- **THEN** the diagnostic SHALL identify that decision without exposing request identifiers

#### Scenario: Act on a transaction timer

- **WHEN** Debug is enabled and expiration causes a retry, timeout or retirement
- **THEN** the transaction diagnostic SHALL distinguish the timer action from ordinary message processing
