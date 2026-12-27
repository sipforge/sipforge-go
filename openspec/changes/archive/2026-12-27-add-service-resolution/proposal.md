## Why

Applications using configured DNS need to resolve an advertised service to ordered targets with addresses while retaining the distinction between absent service data and unresolved targets.

## What Changes

- Resolve service SRV questions and aggregate the requested families of target addresses.
- Reuse matching Additional records, preserve priority, weight and port, and distinguish the sole root target.
- Support independent cancellation, synchronous cache completion and explicit base-domain fallback choices.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `dns-resolution` adds SRV-based service lookup with bounded aggregation and typed cancellation.

## Impact

Covers DNS resolution handoff requirements 19–26. SIP location policy follows in its own change. Network and cache behavior reuse the configured resolver.
