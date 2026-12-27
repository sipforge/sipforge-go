# Counted text foundations

## Why

SIP parsers and writers need byte operations with predictable bounds and ownership. Establish the module and verify these operations before introducing the scanner or any public API.

## What Changes

- Initialize the pure Go module at the approved Go 1.25.0 baseline.
- Reuse slices, `copy`, `bytes` and `strconv` directly where they satisfy the contract.
- Implement internal percent encoding and decoding, ASCII-folded comparison and checked decimal prefix conversion.

## Capabilities

### New Capabilities

- `text-utilities` provides counted operations and ASCII conversion for later parsers and writers.

### Modified Capabilities

## Impact

The change adds `go.mod`, the `internal/text` package and local tests. It adds no public library API or third-party dependency.
