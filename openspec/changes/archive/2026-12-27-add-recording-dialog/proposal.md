## Why

Applications need interoperable signaling for a persistent SIP recording dialog, with independent SRC and SRS roles and application-owned recording policy.

## What Changes

- Enable recording invitation verification and advertise siprec explicitly.
- Identify role markers on initial INVITE and prepare the role's own Contact feature parameter.
- Use the native INVITE session exchange for SRC offers and SRS offerless invitations.
- Carry Pion full SDP and recording metadata as independent entities, with corrected media type and explicit legacy reception.
- Verify recording labels and SDP stream rules and exercise the existing mutual TLS policy on recording signaling.

## Capabilities

### New Capabilities

- `sip-session-recording` adds initial recording-dialog signaling, role identification, SDP and metadata carriage.

### Modified Capabilities

None.

## Impact

Maps recording handoff requirements 1–19 and 34. Recording media, consent, metadata interpretation and transport selection remain application policy. The initial exchange uses existing transaction and session ownership. Recording update processing and metadata state follow in change 76.
