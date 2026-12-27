# Proposal

## Why

SIP over a reliable stream needs endpoint-owned connection acquisition and reuse, bounded ordered framing, and exactly-once completion of writes accepted during establishment.

## What Changes

- Start TCP listeners with distinct bound and published addresses and acquire retained pending or connected transports by observed peer.
- Frame incoming streams automatically and keep explicitly held frames independent of subsequent reads.
- Queue counted sends through establishment and distinguish graceful withdrawal, disconnection, idle expiry and final destruction.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-transports` adds plain TCP listener and connection ownership, framing, send admission and expiry.

## Impact

Covers handoff `sip-transports` 26–39. Uses the existing endpoint scheduler, raw TCP socket service, bounded SIP parsing and receive dispatch. No additional dependencies.
