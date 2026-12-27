## Why

Timers and endpoint services need deterministic cleanup on startup failure, shutdown and last release. Shared resources need an explicit way to protect live use and diagnose ownership mistakes.

## What Changes

- Add local service cleanup and protected shared-resource lifetime primitives in the root package.
- Add optional bounded reference diagnostics and cover concurrent finalization and ownership errors.

## Capabilities

### New Capabilities

- `runtime-lifecycle` defines service cleanup, stable errors and shared-resource ownership.

### Modified Capabilities

## Impact

The root package gains private implementation for use by timer scheduling and endpoint services. No module directives or dependencies change.
