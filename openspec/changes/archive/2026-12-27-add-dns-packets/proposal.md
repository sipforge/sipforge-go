## Why

The configured DNS resolver needs packet and result ownership contracts beyond the platform hostname lookup.

## What Changes

- Write exact-length recursive Internet-class queries into caller storage.
- Decode counted DNS packets with independent section and record values, including compressed names and opaque data.
- Duplicate selected sections and extract bounded addresses from direct and aliased answers.
- Evaluate the candidate codec against the approved packet contract and record the selected implementation.

## Capabilities

### New Capabilities

- `dns-messages` adds query construction, packet decoding and bounded address extraction.

### Modified Capabilities

None.

## Impact

Maps all 20 requirements in the DNS message handoff. Adds the `dns` packet package. Network resources, caching and asynchronous configured resolution follow in separate changes.
