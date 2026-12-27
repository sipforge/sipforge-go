# Proposal

## Why

SIP transports and message preparation need an endpoint with its own services, ordered module hooks, local capabilities and frozen parser registrations.

## What Changes

- Add endpoint creation, automatic service progress, shutdown and synchronous exit hooks.
- Add bounded module registration and removal with stable traversal order and hook failure handling.
- Add endpoint-local Accept, Allow and Supported capabilities and a frozen SIP header parser registry.
- Return owned Go errors with stable causes across endpoint retirement.

## Capabilities

### New Capabilities

- `sip-endpoint` covers endpoint identity, services, lifecycle and capabilities.

### Modified Capabilities

- `runtime-lifecycle` adds endpoint-scoped startup, teardown and error availability.
- `sip-header-fields` adds custom parser registration and recoverable error handling.

## Impact

Adds the approved root `NewEndpoint`, `RegisterModule` and `Close` entry points, scoped capability and lifecycle operations, and a configured `sip.Parser` registry. The change covers [sip-endpoint 1–12, 20–22](../../../docs/coverage.md#sip-endpoint), [runtime-lifecycle 9–10](../../../docs/coverage.md#runtime-lifecycle) and [sip-header-fields 35–38](../../../docs/coverage.md#sip-header-fields).
