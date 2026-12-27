# extract timer scheduler

## Why

Endpoint scheduling is shared by transport, registration and transaction lifetimes. The scheduler has independent queue and entry ownership.

## What Changes

Move the deadline and worker scheduler into `internal/scheduler`. Keep its resource holds in `internal/lifetime`. Expose the distinction between an active pending occurrence and an entry that still owns execution. Preserve the deadlines, rearm behavior, callback order and cancellation rules in timer-scheduling and runtime-lifecycle.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
