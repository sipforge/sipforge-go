# Proposal

## Why

An established SIP dialog needs a negotiated expiration and a refresher that works across INVITE and UPDATE. The existing session controls those exchanges and can maintain the timer without duplicating transport, offer ownership or teardown.

## What Changes

- Add opt-in timer support, per-session policy and independent cancellation of timer activity.
- Negotiate Session-Expires and Min-SE, advertise timer, select the refresher by exchange role and handle bounded 422 correction.
- Schedule refresh, expiry and ordinary BYE on the exact active dialog, using existing UPDATE and re-INVITE operations.
- Keep timer outcomes, transaction notification and SDP completion independent.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-invite-extensions` adds the session timer profile, renewal, interval correction and expiration.

## Impact

Traceability covers `handoff/openspec/specs/sip-invite-extensions/spec.md` requirements 33–53. The invite service owns the timer policy and active dialog state. The endpoint supplies its bounded scheduler and exact transmitted response time. SIP messages retain the existing header and SDP value models. Trickle-aware refresh description construction follows change 59.
