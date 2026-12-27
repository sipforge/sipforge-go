# Proposal

## Why

Initial INVITE transactions and dialog branches are available. Applications need an owned session that coordinates their state, success ACKs, initial server response replay, and full SDP offer and answer placement.

## What Changes

- Associate an initial UAC or UAS session with a SIP dialog and expose state, transaction progress, offer and answer completion, and retained terminal cause.
- Prepare and submit initial requests and responses, handle direct or delegated success ACKs, and replay the successful ACK for a repeated matching final.
- Supply timed server success retransmissions, stop on the matching ACK, and handle the bounded initial timeout path.
- Verify initial invitations without sending, and provide owned rejection responses for unsupported options or content and unacceptable offers.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-invite-sessions` adds initial client and server sessions, SDP exchange, execution and verification.

## Impact

Extend the `invite` package over the accepted dialog, transaction and body APIs. Reuse root transport replay and endpoint timer ownership for the session's opt-in success delivery. Scope covers [INVITE sessions 1–10, 12, 19, 28–33 and 37–38](../../../handoff/openspec/specs/sip-invite-sessions/spec.md#L9). General local and peer termination and fork policy belong to 50. The full modification and missing-ACK requirement remains owned by 52. [RFC 3261 §§13.2–13.3](https://www.rfc-editor.org/rfc/rfc3261.html#section-13.2) · [RFC 6026 §7](https://www.rfc-editor.org/rfc/rfc6026.html#section-7) · [RFC 3264 §4](https://www.rfc-editor.org/rfc/rfc3264.html#section-4)
