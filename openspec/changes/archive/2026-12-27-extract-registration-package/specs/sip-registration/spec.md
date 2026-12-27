## ADDED Requirements

### Requirement: Public Go registration client

The Go registration package SHALL own the REGISTER client, its binding state, retry and renewal policy, and operation callbacks. Endpoint services SHALL continue to own transaction admission, timers and transport lifetime.

#### Scenario: Register through the public package

- **WHEN** a caller constructs a registration client for an existing endpoint and sends a prepared REGISTER
- **THEN** the client SHALL observe and complete the same operation through the existing endpoint and SHALL preserve the accepted transport, credential retry and renewal behavior
