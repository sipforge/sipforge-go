# Proposal

## Why

SIP transports need continuously owned socket chains, whole-stream writes and a clear boundary between read suppression and send cancellation during close. Later endpoint scheduling also needs comparative evidence from bounded workloads.

## What Changes

- Add an internal active socket over registered UDP, TCP, listener and establishment resources.
- Deliver continuous stream, datagram and accept callbacks with explicit continuation, saved stream bytes, actual errors and independent accepted sockets.
- Support partial and whole writes, callback policy, connection establishment and cancellation with defined close ordering.
- Run all three test-only scheduling experiments specified by the roadmap before using their results in later transport and endpoint changes.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `network-io` adds active socket chains, whole sends and close behavior.

## Impact

Adds internal active socket helpers and test-only dispatch prototypes for [network-io 21–35](../../../docs/coverage.md#network-io). No public API or new dependency is introduced.
