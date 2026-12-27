# Proposal

## Why

INVITE reception needs server-specific provisional delivery, failure replay and ACK matching. Successful responses also need a retained transaction that can absorb INVITE retransmissions while the transaction user handles successful-response reliability.

## What Changes

- Register and feed an INVITE server transaction using the existing endpoint event lane.
- Send 100 Trying in the ordinary server profile and support an explicit early-response guarantee.
- Deliver provisional and final responses and implement Timers G, H and I for failure.
- Retain Accepted through Timer L and forward owner-supplied successes and applicable ACKs.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-invite-transactions`: Add server admission, response delivery, failure ACK matching and Accepted retention.

## Impact

Reuse the existing transport routing, counted replay, registration and timer scheduler. Cover [SIP INVITE transaction requirements 12–21 and 23–24](../../../handoff/openspec/specs/sip-invite-transactions/spec.md#L130), including the configured client and server timer scenario. CANCEL, dialog ACK construction and session reliability remain in their corresponding changes.
