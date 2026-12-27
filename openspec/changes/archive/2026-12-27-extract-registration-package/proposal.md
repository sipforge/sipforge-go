## Why

The root package owns registration policy, renewal, binding state and
application callbacks alongside the endpoint runtime. Move that state and
behavior into its public domain package.

## What Changes

- **BREAKING** Replace the root registration constructor and types with
  `registration.NewClient(endpoint, options)` and package-owned types.
- Keep endpoint preparation, transaction admission, scheduling and transport
  references behind a temporary registration port.
- Migrate the REGISTER and registration-related NAT acceptance tests.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-registration` adds the public Go registration package boundary.

## Impact

The client changes import path. REGISTER behavior, callback ordering,
transport binding, timers and structured diagnostics retain their existing
contracts.
