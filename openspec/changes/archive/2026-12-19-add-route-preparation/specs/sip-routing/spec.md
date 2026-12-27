## Purpose

Define the owned SIP request and response destination values, reversible request route edits and observed Via metadata available before name resolution or transmission.

## ADDED Requirements

### Requirement: Read-only SIP next-hop calculation

A request route inspection SHALL select the first Route URI or current Request-URI without mutation. A SIP/SIPS destination SHALL retain the selected port and transport preference and use its nonempty `maddr` for the host. A selected IPv6 literal SHALL use the matching IPv6 transport variant. Calculation SHALL return independently owned values.

#### Scenario: Inspect through a route with its own preference

- **GIVEN** a request with an explicit target and a first SIP Route specifying a transport and `maddr`
- **WHEN** the caller inspects its destination
- **THEN** the destination SHALL reflect that Route and the original request target and Route rows SHALL remain intact

### Requirement: Reversible request route preparation

Preparation SHALL preserve no-route and loose requests. Strict preparation SHALL promote the first Route URI, preserve the order of the remaining Route values and append the former Request-URI. An intact repeated preparation SHALL select the original strict hop. Restoration SHALL recover the original target and first Route field parameters without replacing unrelated edits.

#### Scenario: Restore a strict first route

- **WHEN** the caller prepares a strict Route twice and then restores it twice
- **THEN** the prepared route SHALL remain stable across both preparations
- **AND** restoration SHALL recover the original routing values once

#### Scenario: Select a locally hidden Route

- **GIVEN** a first SIP Route with the URI parameter `hide` and the explicitly enabled local profile
- **WHEN** the caller prepares and serializes the request
- **THEN** preparation SHALL select that next hop and preserve the visible routing values
- **AND** the wire SHALL omit the locally marked Route

### Requirement: Request transport security and selection

SIPS SHALL impose a secure hop requirement regardless of the automatic helper preference. Preparation SHALL account for the selected URI and first Route after a strict edit or local omission. An incompatible attached live transport SHALL be rejected before mutation. A first unsupported Route or absent route for a non-SIP target SHALL fail before mutating routing values.

#### Scenario: Original SIPS target through a SIP Route

- **WHEN** a caller prepares a request with an original SIPS target and a SIP next hop
- **THEN** the helper SHALL choose TLS by default
- **AND** disabling automatic preference SHALL retain the secure hop requirement
- **AND** the transport admission SHALL reject a nonsecure selected transport

### Requirement: Observed top Via annotation

Network request parsing SHALL expose the observed source IP as top Via `received` and fill a bare `rport` with the observed positive source port. An absent `rport` and lower Via values SHALL remain unchanged. Parsed annotation SHALL preserve the counted input frame bytes.

#### Scenario: Receive a request with bare rport and another Via

- **WHEN** a valid network request is delivered to endpoint ingress
- **THEN** the first Via SHALL expose the actual peer address and requested port
- **AND** lower Via values and retained input bytes SHALL remain intact

### Requirement: Response destination and borrow

Response calculation SHALL derive an owned host candidate from Via and incoming transport metadata. An eligible reliable flow SHALL take precedence. UDP `maddr` SHALL select the host and otherwise `rport` SHALL select the observed peer without replacing the advertised host candidate port. Immediate transport access SHALL remain within the receive scope without an extra caller reference. UDP immediate submission SHALL use the original bound socket.

#### Scenario: Select the live response flow with a host fallback

- **WHEN** a request permits an immediate reliable or symmetric UDP response
- **THEN** the immediate route SHALL identify the observed peer and incoming transport within a protected scope
- **AND** the host candidate SHALL remain independently available after the scope ends
- **AND** calculation SHALL leave Via values intact

#### Scenario: Replace the UDP socket during an existing borrow

- **GIVEN** a receive clone holding a response route with `rport`
- **WHEN** the original UDP socket is replaced during an immediate-route callback
- **THEN** submission using that borrow SHALL fail without consuming the caller's message
- **AND** the clone SHALL continue to expose the owned host candidate
