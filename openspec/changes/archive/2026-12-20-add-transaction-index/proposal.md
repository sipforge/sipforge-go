# Proposal

## Why

The endpoint can send stateless SIP messages. Stateful non-INVITE handling needs an endpoint-owned registry that distinguishes transactions, retransmissions and merged requests before the state machines are added.

## What Changes

- Add an opt-in transaction receive stage and a bounded registry per endpoint.
- Register unsent client and ordinary server transactions with owned lookup identities.
- Route matching messages to the transaction's owner and discard unmatched responses at the transaction stage.
- Provide retained and scoped lookup, merged-request detection, synchronous termination and automatically scheduled retirement.
- Preserve retained snapshots through retirement and clean up transaction ownership with the endpoint.

## Capabilities

### New Capabilities

- `sip-non-invite-transactions` defines ordinary transaction indexing, receive matching and retirement.

### Modified Capabilities

None.

## Impact

Adds transaction configuration, creation, lookup and retirement APIs. Reuses endpoint module traversal, typed Via and CSeq, internal resource references and the existing timer scheduler. This change covers [SIP non-INVITE transaction requirements 1–11](../../../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L9). State machines and retransmissions follow in change 34.
