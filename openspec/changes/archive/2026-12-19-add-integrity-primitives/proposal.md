## Why

Future SIP consumers need verified standard-library operations for the input counts and wire encodings defined in the handoff. Establish interoperability fixtures and caller-buffer rules before wiring those operations into protocol flows.

## What Changes

- Verify known digest and HMAC vectors through the existing Go standard library.
- Verify canonical standard Base64 and the returned extent when caller storage has unused bytes.

## Capabilities

### New Capabilities

- `integrity-utilities` records interoperable byte and storage contracts for future consumers.

### Modified Capabilities

## Impact

This change adds independent compatibility tests in the root package. The protocol algorithms and their enabled policies belong to the owning consumer changes.
