## ADDED Requirements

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
