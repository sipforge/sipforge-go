## ADDED Requirements

### Requirement: Transport package owns native ingress state

The Go transport implementation SHALL own UDP binding generations and
stream frame reads. Endpoint admission SHALL preserve the shared socket,
frame and callback lifetimes across the package boundary.

#### Scenario: Preserve socket identity on restart

- **WHEN** a caller restarts a retained UDP socket or replaces it with a different socket
- **THEN** the transport binding SHALL preserve the generation on reuse and advance it on replacement

#### Scenario: Read a fragmented stream with a retained frame

- **WHEN** a stream must grow its reader buffer while an older frame is retained
- **THEN** growth SHALL respect the endpoint budget and leave the retained frame intact
