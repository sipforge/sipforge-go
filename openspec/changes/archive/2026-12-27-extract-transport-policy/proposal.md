## Why

Endpoint transport admission is currently mixed with TLS policy, datagram
socket preparation, and incremental stream framing. Move the reusable
transport work to the owning package before moving the live handles.

## What Changes

- Move TLS client policy and verification snapshots, UDP socket options and
  restart preparation, and a reusable incremental SIP stream framer into
  `transport`.
- Adopt those operations for live endpoint transport paths.
- Keep delivery, resource admission and transition publication with the
  endpoint during this stage.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-transports` adds Go transport package entry points for transport policy.

## Impact

Public transport options and policy can be imported from `transport`.
Root callers retain the same options through aliases.
