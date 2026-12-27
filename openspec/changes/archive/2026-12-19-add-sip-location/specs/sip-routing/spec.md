## ADDED Requirements

### Requirement: Built-in numeric and platform SIP location

Without a provider or configured DNS, location SHALL use numeric addresses directly and use platform address lookup for names. An explicit port SHALL remain unchanged. An unspecified transport SHALL resolve to TLS for secure targets, TCP for reliable targets, and UDP otherwise. Default ports SHALL be 5061 for TLS and 5060 for UDP or TCP.

#### Scenario: Locate literals inline

- **WHEN** a caller locates a numeric target with an explicit or default port
- **THEN** completion SHALL occur before submission returns with one named candidate and zero priority and weight
- **AND** its transport variant SHALL use the effective socket address family without DNS

#### Scenario: Locate a hostname with an explicit IPv6 transport

- **WHEN** platform lookup resolves a hostname for an explicitly IPv6 SIP transport
- **THEN** location SHALL use only IPv6 candidates with the requested or default port
- **AND** successful platform lookup SHALL complete before submission returns
- **AND** the endpoint SHALL use no SIP SRV or NAPTR lookup

### Requirement: Replaceable application location provider

An installed provider SHALL receive every admitted target with its host, port and preference, including IP literals. Its valid results SHALL preserve order, endpoint addresses, names, priority and weight within capacity. The completion SHALL preserve its status and the original caller's correlation. Removing the provider SHALL restore built-in behavior when location is idle.

#### Scenario: Provider chooses a different port for a literal

- **WHEN** a provider completes an admitted numeric lookup inline with its own usable TCP endpoint
- **THEN** the caller's completion SHALL run inline with that endpoint and its provider metadata

#### Scenario: Remove an idle provider after a failed name lookup

- **WHEN** the installed provider completes with an error and is subsequently removed
- **THEN** the caller SHALL receive that error
- **AND** a later literal lookup SHALL use the built-in path

### Requirement: Bounded location completion and security

An admitted location SHALL complete once with a status and any owned results. Rejection SHALL return an error before completion. Cancellation and endpoint closure SHALL settle pending operations. A secure target SHALL admit only secure result transports.

#### Scenario: Cancel a deferred provider operation

- **GIVEN** a provider that has saved the completion for later use
- **WHEN** its caller cancels an admitted location
- **THEN** completion SHALL report cancellation once and late provider completion SHALL have no effect

#### Scenario: Provider supplies an insecure candidate for a secure target

- **WHEN** a provider returns a nonsecure endpoint as a successful candidate for a secure SIP target
- **THEN** completion SHALL fail without providing the insecure endpoint

#### Scenario: Bound pending operations and candidate results

- **WHEN** an endpoint's location limit is already occupied
- **THEN** another submission SHALL fail without invoking a completion
- **AND** a valid candidate result SHALL retain its order up to the configured capacity
