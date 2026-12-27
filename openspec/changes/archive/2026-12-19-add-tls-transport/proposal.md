# Proposal

## Why

SIP over TLS requires the verified secure socket and the endpoint's counted stream framing and send ownership to work together. An outbound transport may be acquired while negotiation is pending, and its queued SIP payload must stay local until verification succeeds.

## What Changes

- Register TLS listeners and acquire retained outbound transports under reusable authenticated client policies.
- Expose detached local negotiation diagnostics and failed accepts without exposing secure socket handles.
- Deliver framed SIP over authenticated plaintext operations, preserve inline and pending send outcomes, and retire TLS connections through the stream lifecycle.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-transports` adds TLS listener and acquisition, authenticated publication, framed delivery and secure retirement.

## Impact

Covers handoff `sip-transports` 5 and 40–49. Reuses the secure socket profile and endpoint stream ownership archived in changes 21, 22 and 28. No new dependency or Go version change.
