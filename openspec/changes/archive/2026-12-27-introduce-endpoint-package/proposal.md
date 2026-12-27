# introduce endpoint package

## Why

Endpoint composition still shares private state with the signaling adapters. Give that assembly a stable defining package before transferring its remaining domain operations, so callers can keep the same construction entry point during the migration.

## What Changes

Move the endpoint composition and its current private integration into `endpoint`. Move white-box tests with their current owner. Keep public root entry points as type aliases, constants, error values and forwarding constructors. Canonical reflection names follow the defining `endpoint` package. Domain extractions remain separate stages in the roadmap.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
