## ADDED Requirements

### Requirement: Transport package listeners

TCP and TLS listener handles SHALL belong to the Go transport package.
Listener closure SHALL withdraw the endpoint factory and join native
accept work while already established connections retain their independent
lifetime.

#### Scenario: Close an endpoint-created listener

- **WHEN** a caller closes a live transport listener
- **THEN** the underlying listener and acceptance work SHALL retire and an established connection SHALL remain usable according to its own lifetime
