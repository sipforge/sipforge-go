# Extract lifetime services

## Why

Endpoint assembly, transport, dialogs, transactions and timers share reference ownership and cleanup mechanics. The lifetime service has its own synchronization and can be an independent package.

## What Changes

Move resource ownership and diagnostic tracking into internal/lifetime. Move the unit tests alongside the implementation and keep endpoint integration assertions.

## Impact

Preserve the reference release, retention, retirement and reporting contracts in the runtime and shared-buffer requirements and ADRs 0001, 0002 and 0005.
