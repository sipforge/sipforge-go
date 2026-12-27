# sip-routing Specification

## Purpose
Define the owned SIP request and response destination values, reversible request route edits and observed Via metadata available before name resolution or transmission.

## Requirements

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

### Requirement: Select configured DNS for SIP names

With explicitly configured DNS, built-in location SHALL continue to resolve literals without DNS. A hostname with an explicit port SHALL use address questions directly and retain that port. Ordinary transport SHALL request A and AAAA. Explicit IPv6 transport SHALL request only AAAA. Any usable family SHALL suffice and all-family NXDOMAIN SHALL retain a DNS name error.

#### Scenario: An explicit default port bypasses service discovery

- **WHEN** a caller supplies a hostname and TCP port 5060
- **THEN** the resolver SHALL request the selected address families for the hostname and preserve port 5060
- **AND** it SHALL send no NAPTR or SRV question

### Requirement: Resolve the selected SIP SRV service

An omitted-port hostname SHALL use one transport-specific SRV owner, selecting `_sip._udp`, `_sip._tcp` or `_sips._tcp`. The resolver SHALL omit NAPTR. It SHALL preserve usable SRV target names, ports, priorities and weights, with concrete transport families and secure selection. Lower priorities SHALL precede higher priorities up to endpoint capacity.

#### Scenario: Retain multiple equally preferred targets

- **WHEN** two advertised targets share a priority and a third usable target has higher numeric priority
- **THEN** both earlier targets SHALL precede the third and preserve each record's metadata

### Requirement: Apply SIP fallback to missing service data

An initial SRV NXDOMAIN, empty non-referral success or exhausted SRV exchange SHALL trigger an original-host address lookup with the selected families and default transport port. A sole root target SHALL report explicit unavailability. Unresolved advertised targets SHALL be omitted without triggering original-host fallback.

#### Scenario: Separate initial timeout from an advertised target failure

- **WHEN** the SRV question exhausts retries
- **THEN** the resolver SHALL resolve the original hostname at the default port
- **AND** an exhausted address query for an ordinary advertised target SHALL leave original-host fallback unused

### Requirement: Complete configured locations exactly once

Configured SIP DNS SHALL use the existing location admission, token and cancellation contract. Fully cached successful address or SRV lookups SHALL complete before return without a wire query. Cold work SHALL progress automatically and complete once. Closing one endpoint SHALL settle its own requests while its caller-owned resolver remains available to other users.

#### Scenario: Complete a repeated cached service lookup inline

- **WHEN** a caller repeats a cached and usable SRV location with a new correlation token
- **THEN** completion SHALL run inline with that token and the same owned endpoints

### Requirement: Observe configured SIP DNS at the routing boundary

The endpoint SHALL use captured trace correlation for deferred configured resolution and classify SIP fallback and terminal outcomes. Diagnostics SHALL omit hostnames, learned addresses, packet records and raw application errors. Resource refusals SHALL follow the endpoint logging severity policy.

#### Scenario: Trace a fallback without exposing naming details

- **WHEN** a cold traced location falls back after missing SRV data
- **THEN** diagnostic events SHALL carry the admission trace and the classified outcome without the private hostname

### Requirement: Standalone SIP route planning

The Go routing package SHALL calculate request plans and response targets
from SIP messages and transport metadata without an endpoint or network I/O.
Endpoint preparation SHALL use that policy while retaining ownership of
reversible message edits and admission of live transports.

#### Scenario: Inspect a strict first Route

- **WHEN** a caller plans a request with a strict first Route and a SIPS requirement
- **THEN** the plan SHALL preserve secure transport selection, identify the strict rewrite and leave the message unchanged

#### Scenario: Select a response host from Via

- **WHEN** a caller provides a request Via with received and maddr values
- **THEN** the datagram response target SHALL prefer maddr and the reliable response target SHALL prefer received while both retain sent-by as the reference identity

### Requirement: Standalone SIP location policy

The Go routing package SHALL support numeric and platform lookup and the accepted configured DNS profile independently of an endpoint. Endpoint location SHALL preserve provider precedence, resource bounds, completion ownership and diagnostic isolation.

#### Scenario: Explicit port bypasses service discovery

- **WHEN** a caller resolves a DNS target with an explicit port and an IPv6 transport preference
- **THEN** resolution SHALL request only IPv6 addresses without service discovery and SHALL preserve the supplied port and protocol

#### Scenario: Literal bypasses resolution

- **WHEN** a caller locates a numeric SIP or SIPS destination
- **THEN** the result SHALL use the literal address without invoking either a platform or configured DNS lookup
