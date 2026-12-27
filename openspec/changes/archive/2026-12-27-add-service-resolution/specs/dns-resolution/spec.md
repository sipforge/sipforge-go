## ADDED Requirements

### Requirement: Resolve and own a service request

The helper SHALL query the concatenated service prefix and domain as IN SRV when a cached result is unavailable. It SHALL return a pending identity for cold accepted work and one aggregate result. A fully cached operation SHALL complete inline without a handle. The operation SHALL own its memory and result.

#### Scenario: Only the service packet is immediately available

- **WHEN** cached SRV data refers to a target without reusable addresses
- **THEN** the helper SHALL return a pending identity and wait for the required address lookup

### Requirement: Aggregate ordered advertised endpoints

The helper SHALL return each usable advertised target with its name, advertised port, priority, weight and typed addresses in ascending priority order. A sole root target SHALL report explicit service unavailability.

#### Scenario: Preserve ordering and metadata

- **WHEN** a response advertises multiple usable targets with differing priorities
- **THEN** the result SHALL preserve their SRV metadata and place the lowest priority values first

### Requirement: Select requested address families

A service request SHALL resolve IPv4 by default, both families in dual mode and IPv6 in IPv6-only mode. Matching Additional data SHALL satisfy only its requested family for the owning target. The helper SHALL query any requested family absent from usable Additional data.

#### Scenario: Ignore addresses outside the requested family

- **WHEN** an IPv6-only request receives a target with matching Additional A data alone
- **THEN** it SHALL resolve AAAA for that target and exclude the IPv4 data

#### Scenario: An Additional address expires before its cached SRV answer

- **WHEN** a caller reuses a finite cached SRV answer after the shortest TTL of an Additional address set for one owner and family has elapsed
- **THEN** service resolution SHALL request the affected address family and retain the other usable records

### Requirement: Apply fallback only to missing service data

Initial SRV NXDOMAIN SHALL trigger only explicitly selected base-domain address families. Without such a choice it SHALL report the DNS name error. A default request SHALL attempt base-domain A after NOERROR with no answers and no referral. A fallback success SHALL use the default port and zero priority and weight.

#### Scenario: Fallback retains the available family

- **WHEN** a dual-family fallback returns addresses only for AAAA
- **THEN** the helper SHALL report one default-port entry containing those IPv6 addresses

### Requirement: Omit unresolved advertised targets

An ordinary SRV target without usable requested addresses SHALL be omitted without querying the original base domain as fallback. When another target is usable the aggregate SHALL succeed. If a target NXDOMAIN leaves no usable target, the helper SHALL report the DNS name error with a present empty result.

#### Scenario: The sole advertised target has no DNS name

- **WHEN** its address question completes with NXDOMAIN
- **THEN** the service operation SHALL return an empty result and DNS name error

### Requirement: Settle a service identity once

Cancellation SHALL settle only the selected pending service identity. Silent cancellation SHALL suppress its callback. Explicit notifying cancellation SHALL complete with cancellation and no result before returning and SHALL suppress any later ordinary completion.

#### Scenario: Cancel while the target query is pending

- **WHEN** a caller cancels an admitted service identity with notification
- **THEN** the cancellation call SHALL notify once without a result even if the target exchange later receives a reply

### Requirement: Report service outcomes with safe diagnostics

Configured structured diagnostics SHALL trace aggregate completion using neutral admission correlation. They SHALL classify cancellation, service status and local capacity while keeping service names, learned peer addresses, records and raw errors private.

#### Scenario: Complete a traced asynchronous service operation

- **WHEN** a service request finishes on another goroutine after resolving targets
- **THEN** its aggregate diagnostic SHALL carry the admission trace and a safe result category
