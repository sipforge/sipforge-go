## Why

SIP routing and transports need typed endpoint values with unambiguous interpretation of ports, address families and IPv6 zones. Syntax handling must be independent of platform DNS lookup and share the standard Go representations.

## What Changes

- Verify direct use of Go numeric address operations, comparisons and wildcard detection.
- Add internal endpoint splitting, conversion through a narrow resolver boundary, profile checks and counted rendering with independent bracket and port options.
- Preserve scope and flow metadata during copies.

## Capabilities

### New Capabilities

- `network-addresses` defines numeric values, split and full endpoint syntax, rendering and copy behavior.

### Modified Capabilities

## Impact

The root package gains private endpoint functions built around `netip.AddrPort`. The next change integrates platform hostname lookup and configured family conversion.
