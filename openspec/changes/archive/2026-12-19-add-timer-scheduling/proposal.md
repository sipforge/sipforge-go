## Why

Endpoint services need ordered one-shot deadlines that progress while the application is idle. Cancelling an occurrence and claiming its callback must agree on which path owns the resource hold.

## What Changes

- Add bounded automatic timer scheduling, reusable entries and cancellable delivery.
- Keep owner-local callbacks and per-occurrence references through dispatch, cancellation and shutdown.

## Capabilities

### New Capabilities

- `timer-scheduling` defines relative deadlines, automatic one-shot delivery and cancellation.

### Modified Capabilities

- `runtime-lifecycle` defines resource ownership by timer occurrences.

## Impact

The root package gains a private scheduler for later endpoint integration. It uses standard Go concurrency, deadlines and heaps.
