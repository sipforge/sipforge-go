# Proposal

## Why

Concurrent endpoint UDP sends on one socket are rejected while the single write direction is occupied, even when endpoint and socket resource budgets have space. The accepted [performance baseline](../2027-01-02-add-performance-load-harness/evidence.md) reproduced the occupied-direction error in 3,339 of 8,000 submissions with four workers.

## What Changes

- Allow independent prepared SIP and raw UDP writes to wait for the registration's write slot within existing operation and byte budgets.
- Preserve synchronous send results, pre-commit ownership, per-operation cancellation, deadline isolation, UDP restart and retirement.
- Measure a matched local concurrency probe and end-to-end trials, with separate accounting for capacity and successful completion.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `network-io`: Define bounded waiting for independent prepared UDP writes and cancellation before transfer.

## Impact

The private socket service and endpoint integration tests. No public API, protocol timer, dependency or default quota changes. Existing stream and active-socket lane policies remain applicable.
