## Why

Explicitly configured DNS needs decoded replies, predictable retry behavior and per-resolver cache and cancellation contracts.

## What Changes

- Add a configured UDP resolver with bounded automatic progress, response association and server probing.
- Add owned per-query results, shared exchanges, independent subscriptions, cache controls and notifying destruction.
- Integrate optional resolver diagnostics with the structured logging facade.

## Capabilities

### New Capabilities

- `dns-resolution` adds a packet-level configured resolver and cache.

### Modified Capabilities

None.

## Impact

Covers DNS resolution handoff requirements 1–18 with the approved automatic-progress adaptation. SRV aggregation and SIP location integration remain separate changes.
