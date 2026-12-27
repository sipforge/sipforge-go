## Purpose

Define automatic configured UDP resolution, independent subscriptions and per-resolver DNS packet cache ownership.

## ADDED Requirements

### Requirement: Configure automatic UDP resolution

The resolver SHALL provide readable, updateable settings and numeric UDP server endpoints. An uncached accepted submission SHALL retain its own immutable IN query and progress automatically without application polling. A missing configured path or exceeded admission limit SHALL reject uncached work without invoking its callback.

#### Scenario: Cold local peer

- **WHEN** a caller submits an uncached name with a configured peer and there is no cached or shared result
- **THEN** the resolver SHALL return a pending handle and transmit a recursive single-question IN query to that address and port
- **AND** matching replies and due retry deadlines SHALL progress without another call

### Requirement: Associate and report DNS replies

Before accepting a reply, the resolver SHALL match the sent socket endpoints, transaction ID, response opcode and decoded question name, type and class. It SHALL preserve decoded NOERROR and NXDOMAIN packets as distinct outcomes. Empty NOERROR SHALL be a successful DNS outcome.

#### Scenario: Process a bad ID followed by good replies

- **WHEN** a peer sends an unassociated reply before valid replies for two pending names
- **THEN** only the two valid replies SHALL complete their corresponding subscriptions

### Requirement: Bound retries and select configured peers

The transmission budget SHALL include the initial query and a final reply wait. Retries SHALL preserve transaction association. A silent query SHALL time out once. With newly configured peers, the next cold query SHALL probe them. Once measured, the fastest responding peer SHALL be preferred while its selection is current.

#### Scenario: Probe and renew

- **WHEN** two peers respond at different speeds to the initial query and their state is still current
- **THEN** a subsequent query SHALL use the faster peer
- **AND** resetting server state SHALL make the next query probe both peers

### Requirement: Complete reusable cache results inline

An unexpired cache entry SHALL complete synchronously without a pending handle or wire query. Cache and exchange keys SHALL be scoped by resolver, type and ASCII case-insensitive requested name while preserving final-dot distinctions. Each completion SHALL own its packet independently.

#### Scenario: Reuse an expired and then a renewed entry

- **WHEN** a caller queries a case variant before expiration and the same key after expiration
- **THEN** the first submission SHALL complete inline from cache
- **AND** the subsequent submission SHALL require a fresh resolution path

### Requirement: Set DNS cache lifetime and manual entries

Manual insertion SHALL replace the first-answer owner and type key, or the question key for an empty answer. It SHALL support permanent retention or a finite lifetime. Finite answer-backed entries SHALL use the least answer TTL capped by the maximum TTL. Negative and empty network entries SHALL use their configured lifetime. Zero maximum TTL SHALL disable both manual and network storage. The resolver SHALL expose the entry count.

#### Scenario: Positive and negative lifetimes

- **WHEN** an answer-bearing insertion has two different TTLs and an Additional record with a shorter TTL
- **THEN** its finite lifetime SHALL ignore the Additional TTL
- **AND** a cached NXDOMAIN network outcome SHALL retain its distinct configured lifetime and result

### Requirement: Share an exchange with independent subscriptions

Matching pending work in the same generation SHALL share one exchange. Each subscriber SHALL receive a distinct pending handle and one terminal outcome. Cancellation SHALL only settle the selected subscription and SHALL optionally report synchronous cancellation without a packet. An immediate replacement SHALL be able to join an exchange whose last subscription was silently canceled.

#### Scenario: Cancel one of two callers

- **WHEN** two callers share an exchange and one is canceled with notification
- **THEN** that caller SHALL receive cancellation before cancellation returns
- **AND** the other caller SHALL remain eligible for the ordinary result

### Requirement: Clear cache and isolate reset generations

Clearing the cache SHALL retain permanent entries and discard finite entries. Resetting server state SHALL retain permanent and finite answer-backed entries and discard other finite entries. Either operation SHALL isolate later submissions from prior exchanges while preserving ordinary completion for former subscribers. Prior responses SHALL affect neither current cache contents nor current server measurements.

#### Scenario: Complete two generations in reverse order

- **WHEN** a caller clears or resets, resubmits the same key, and the newly submitted exchange completes before the old one
- **THEN** each subscriber SHALL receive its own result
- **AND** the old result SHALL leave the new cache entry and peer selection unchanged

### Requirement: Destroy subscription and network ownership

Destruction SHALL stop admission, interrupt network work and retire pending handles. Silent close SHALL suppress pending callbacks. Notifying close SHALL synchronously report one cancellation without a decoded packet to each remaining subscriber. Reentrant submission during a destruction callback SHALL be rejected without a callback.

#### Scenario: Destroy with notification

- **WHEN** a resolver with two live subscriptions is destroyed with notification
- **THEN** both subscriptions SHALL receive exactly one cancellation and subsequent submissions SHALL fail

### Requirement: Observe configured DNS using safe diagnostics

Configured resolver diagnostics SHALL be opt-in and service-local. Async completion SHALL use a neutral trace snapshot when available. Diagnostics SHALL classify lifecycle, local errors, overload and protocol outcomes without logging query names, peer identities, wire data or unclassified errors. Output failure SHALL leave resolver outcomes intact.

#### Scenario: Trace a configured exchange privately

- **WHEN** a traced caller submits a cold query containing private data
- **THEN** emitted completion diagnostics SHALL correlate with admission without exposing that data
