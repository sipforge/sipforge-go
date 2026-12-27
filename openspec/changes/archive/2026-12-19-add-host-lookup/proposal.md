## Why

Endpoint construction needs cancellable host resolution with predictable family selection and caller-owned results. Endpoint conversion must preserve the original port and distinguish resolver-provided mappings from unavailable families.

## What Changes

- Add local platform lookup with typed results, controlled family selection and bounded caller storage.
- Preserve endpoint identity on same-family conversion and test resolver-dependent conversion across families.
- Verify direct Go hostname access and query available loopback interfaces without name resolution.

## Capabilities

### New Capabilities

### Modified Capabilities

- `network-addresses` gains synchronous host lookup, endpoint family conversion and local interface querying.

## Impact

The root package gains private host lookup and conversion operations. Ordinary callers work with `netip.Addr` or `netip.AddrPort` values. Platform lookup uses the standard library and adds no dependency.
