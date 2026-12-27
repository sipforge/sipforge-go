## Why

Endpoint traffic already uses domain wire keys and timer profiles. Move the
registered transaction index, event lane, and running protocol deadlines into
the transaction package so it maintains the state used by live SIP traffic.

## What Changes

- Use the transaction registry for primary and merged lookup and byte charges.
- Use domain lifecycle state and serialized work selection for each transaction.
- Advance INVITE and non-INVITE protocol deadlines in the transaction package.
- Keep endpoint SIP I/O, task holds, scheduler access and cross-domain
  publication at their existing serialization boundary.

## Capabilities

### Modified Capabilities

- `sip-non-invite-transactions`: Domain ownership of the live transaction
  registry, event lane and protocol expiry for the Go endpoint.

## Impact

The endpoint continues to supply the application-facing send and receive
contexts. Existing messages, timers, owner callback order and endpoint
diagnostics keep their accepted behavior.
