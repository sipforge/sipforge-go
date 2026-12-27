## Why

TCP and TLS listeners currently mix the native accept lifetime with endpoint
factory selection. Move listener handles and native accept-loop retirement
into the transport package.

## What Changes

- Publish `transport.TCPListener` and `transport.TLSListener` as the live
  listener handles.
- Move native accept-loop start, retry, close and join logic behind those
  types.
- Keep endpoint factory admission, accepted SIP connection registration and
  lifecycle diagnostics at the endpoint.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-transports` adds the live TCP and TLS listener package boundary.

## Impact

Endpoint startup returns the transport listener types. The root aliases
preserve existing listener call sites during the migration.
