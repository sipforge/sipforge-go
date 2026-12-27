## ADDED Requirements

### Requirement: Prepared message admission onto an explicit transport

The endpoint SHALL bound explicit transport work by its registration, operation and encoded storage limits. The selected transport SHALL borrow prepared message state only after validation, ownership transfer and event admission are consistent. Reflected messages SHALL expose read-only parsed values and transport identity.

#### Scenario: Preserve the caller's handle when resources are exhausted

- **GIVEN** a prepared message, an explicit loop and insufficient resources or a closed endpoint
- **WHEN** the caller tries to submit the message
- **THEN** the submission SHALL reject without invoking receive or completion callbacks
- **AND** the caller SHALL retain the prepared reference and may retry or release it
