## ADDED Requirements

### Requirement: Transport package policy

The Go transport package SHALL own TLS policy, datagram socket preparation and incremental stream frame extent. The endpoint SHALL use these operations while retaining the admitted socket, send and frame lifetimes.

#### Scenario: Preserve transport behavior across the package boundary

- **WHEN** endpoint code starts a socket, negotiates TLS, replaces a paused UDP socket or consumes fragmented stream headers
- **THEN** the transport package SHALL supply the existing policy and frame extent and the endpoint SHALL preserve ownership on success and failure
