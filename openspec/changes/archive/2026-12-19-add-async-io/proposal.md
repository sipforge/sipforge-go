# Proposal

## Why

Active SIP transports need bounded socket work, automatic completion and ownership that survives cancellation and retirement races.

## What Changes

- Register Go sockets under a bounded internal I/O service and retain their identities through submitted work.
- Support inline transfers and pending transfers with automatic callbacks, including listener accept and context-cancellable TCP establishment.
- Preserve actual byte counts, typed datagram peers and connection ownership. Define operation reuse, explicit cancellation, per-registration callback policy and retirement.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `network-io` adds the adapted requirements for registered asynchronous socket operations and lifecycle.

## Impact

Adds internal socket execution and operation state for [network-io 10–20](../../../docs/coverage.md#network-io). No public API, caller poll loop or new dependency is introduced.
