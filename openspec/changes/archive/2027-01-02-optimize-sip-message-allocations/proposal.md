# Proposal

## Why

The accepted [performance baseline](../2027-01-02-add-performance-load-harness/evidence.md)
identifies repeated ordered-row growth and temporary response fields as major
allocation sites. The initial benchmark measured 6,736 B and 67 allocations
per request preparation, and 8,296 B and 70 allocations per response.

## What Changes

- Reduce temporary row storage in response field validation and copying.
- Reduce common ordered-header storage growth and redundant allocations in
  independent header copies, while retaining ownership of all mutable bytes.
- Verify exact wire and field behavior and measure component benchmarks and
  matched end-to-end SIP workloads with the preceding UDP change as control.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. Existing `sip-endpoint`, `sip-message-envelope` and `sip-header-fields`
requirements remain authoritative.

## Impact

Private endpoint preparation and SIP envelope storage. No public API, protocol,
parsing, logging, lifetime or dependency change.
