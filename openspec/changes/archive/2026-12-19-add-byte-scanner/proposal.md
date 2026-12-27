## Why

Future SIP readers need a shared cursor for exact byte ranges, including lookahead and whitespace handling. The scanner preserves borrowed spans and reports failure positions to its caller.

## What Changes

- Add internal byte-set construction and edits, bounded lookahead and consumption, and line-aware whitespace modes.
- Verify sharing, exact boundaries, explicit cursor errors and allocation-free successful scanning.

## Capabilities

### New Capabilities

### Modified Capabilities

- `text-utilities` gains counted scanning and byte-set operations.

## Impact

Changes are limited to `internal/text`, its tests and the local behavior specification. There is no new public library API or dependency.
