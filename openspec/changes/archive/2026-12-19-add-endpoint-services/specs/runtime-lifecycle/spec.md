## ADDED Requirements

### Requirement: Stable endpoint error causes

Endpoint setup and operations SHALL report component errors as independent Go values with inspectable causes. Shutdown SHALL preserve returned error causes. Endpoint construction SHALL own its service startup and rollback, with no process-wide status registration.

#### Scenario: Retain an endpoint error through shutdown (handoff runtime-lifecycle 9–10)

- **WHEN** an endpoint operation fails with a component cause and the endpoint eventually closes
- **THEN** the operation error SHALL continue to identify that cause
- **AND** a new endpoint SHALL start with fresh local state
