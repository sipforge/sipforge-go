# Proposal

## Why

Applications need to query, modify and remove registrar bindings through an owned REGISTER operation. The registration client coordinates request identity, submission and completion using the existing endpoint and authentication layers.

## What Changes

- Prepare REGISTER queries, ordinary binding updates, explicit removals and reserved requests with independent configuration and message ownership.
- Submit one operation per client, preserve its Call-ID and wire CSeq across consecutive exchanges, and surface transport, SIP and local failure outcomes separately.
- Continue Digest challenges and valid interval corrections, including explicit abandonment of deferred authentication.
- Expose busy state, current result identity and local destruction with callback suppression. Preserve a reserved deregistration when its client is destroyed.

## Capabilities

### New Capabilities

- `sip-registration` defines preparation, local lifecycle and submission of REGISTER operations.

### Modified Capabilities

- `sip-authentication` applies authenticated retries and deferred abandonment to active REGISTER operations.

## Impact

Extend the root SIP signaling API through a registration client using the existing transport, stateful request and Digest continuation code. Binding confirmation, refresh and Service-Route remain in change 47. Scope covers [registration 1–24](../../../../handoff/openspec/specs/sip-registration/spec.md#L9), [authenticated resubmission](../../../../handoff/openspec/specs/sip-authentication/spec.md#L197) and [deferred abandonment](../../../../handoff/openspec/specs/sip-authentication/spec.md#L351).
