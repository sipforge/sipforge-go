## Why

UDP binding transitions and stream reader storage are still implemented in
the endpoint package. Move the native state and reads into the transport
implementation so endpoint code can focus on SIP admission and dispatch.

## What Changes

- Transfer UDP binding generations, paused-socket ownership and retirement
  to a transport-owned state value.
- Transfer the incremental stream read loop, buffer growth and partial-frame
  deadline to the transport implementation.
- Keep the SIP send handle, endpoint quotas and transaction-facing ownership
  checks at the endpoint boundary.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-transports` adds the live UDP binding and stream input boundary.

## Impact

Endpoint callers continue using its send handle. Native ownership moves
behind the existing activation, shutdown and ingress contracts.
