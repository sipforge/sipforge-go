# Proposal

## Why

SipForge can register and send ordinary non-INVITE transactions. An INVITE needs its own retransmission, timeout, failure acknowledgement and successful response retention rules.

## What Changes

- Register an unsent INVITE client and submit it on one selected transport.
- Deliver provisional and final responses in the required callback order and apply the INVITE timers.
- Derive and send a transaction ACK for failure and replay it for matching repeated failures.
- Deliver matching retransmitted and forked successes through the original Timer M window.

## Capabilities

### New Capabilities

- `sip-invite-transactions`: Client-side INVITE state, transport, timers and failure acknowledgement.

### Modified Capabilities

None.

## Impact

Add an INVITE client API to the existing endpoint and transaction types, using the existing registry, event lane, timer scheduler and counted transport replay. This change covers [SIP INVITE transactions 1–11 and 22](../../../handoff/openspec/specs/sip-invite-transactions/spec.md). Server transactions, CANCEL, dialog ACK and session policy remain in their corresponding changes.
