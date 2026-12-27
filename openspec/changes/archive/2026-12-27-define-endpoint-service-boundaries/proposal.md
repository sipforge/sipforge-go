# Define endpoint service boundaries

## Why

The root package still contains most of the integration and its tests. The approved migration assigns the remaining code to the package that owns its state.

## What Changes

- Record approved service ownership, import direction, and a migration sequence.
- Establish verification and traceability for the Go package layout.

## Impact

Changes architecture and roadmap documentation. Later changes own their code and API migration. The existing specifications retain the accepted SIP behavior.
