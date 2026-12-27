# Proposal

## Why

The asynchronous I/O and SIP transport layers need a local socket boundary that preserves datagram completeness, stream counts and ownership under cancellation.

## What Changes

- Add internal Go UDP binding and datagram operations with typed local and peer endpoints, precise counts and truncation detection.
- Add TCP listener creation and cancellable dialing with an explicit disabled policy. Reuse Go's accept, read, write, deadline and close contracts.
- Use the approved Go replacement for native handles, readiness and numeric option probes.

## Capabilities

### New Capabilities

- `network-io` covers socket lifecycle, counted datagrams and streams, and Go cancellation at the transport boundary.

### Modified Capabilities

None.

## Impact

Adds an internal transport package and local verification for [network-io 1–9](../../../docs/coverage.md#network-io). No public API or external dependency is introduced.
