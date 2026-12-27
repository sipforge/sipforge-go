# Proposal

## Why

Direct non-INVITE transactions provide SIP matching, timers and replay. Applications need a composed response operation and a request helper that follows resolved candidates and delivers one terminal result.

## What Changes

- Construct and submit a stateful response with caller-selected reason, headers and body. Make the optional server transaction available in a protected scope.
- Submit an ordinary stateful request with a terminal callback and optional owned transaction.
- Follow eligible alternate candidates on a new branch while preserving request identity.
- Offer opt-in, scoped inspection of the current attempt's transport.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-non-invite-transactions` gains composite response construction, request completion, failover and scoped pending transport reporting.

## Impact

Adds convenience APIs over endpoint construction, the existing location service and non-INVITE transaction operations. Covers [SIP non-INVITE transaction requirements 30–36](../../../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L333) with the approved protected-borrow and prepared-send ownership adaptations.
