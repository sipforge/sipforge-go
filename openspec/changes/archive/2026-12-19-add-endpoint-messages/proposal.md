# Proposal

## Why

SIP senders need prepared requests and responses with independent message storage, stable response identity and one explicit caller-owned reference.

## What Changes

- Prepare requests from typed or counted text inputs with request identity, a Via slot, default Max-Forwards and optional counted text.
- Prepare responses with an independent copy of the required request fields, default reasons and stable To tags.
- Add prepared send ownership, independent retained handles and opt-in per-endpoint reference diagnostics.
- Introduce the received message view needed to prepare a response.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-endpoint` adds the prepared request and response contract.

## Impact

Adds the approved root `NewRequest`, `NewResponse`, `SendContext` and `ReceiveContext` foundation for [sip-endpoint 23–29](../../../docs/coverage.md#sip-endpoint). Preparation keeps routing and submission for their owning changes.
