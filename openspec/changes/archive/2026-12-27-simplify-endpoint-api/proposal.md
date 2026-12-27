## Why

Domain packages now own the live signaling components. The transition left
duplicate client factories and standalone wire helpers on the endpoint API.

## What Changes

- Use the auth package for client construction and prepare credentials
  through the endpoint send context.
- Use routing and transport packages for standalone destination and type
  operations. Share request field handling without an endpoint wire adapter.
- Keep endpoint preparation, forwarding, dispatch and resource ownership in
  the endpoint. Document and compile the migrated client calls.

## Capabilities

### Modified Capabilities

- `sip-endpoint`: Go composition uses domain constructors and standalone operations.

## Impact

Client factory and standalone helper calls move to domain packages. The
endpoint continues to supply reference ownership, transaction submission,
transport delivery and receive-context verification.
