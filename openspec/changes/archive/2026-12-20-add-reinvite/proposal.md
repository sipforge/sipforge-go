# Proposal

## Why

Applications can establish and end a SIP session. They need to modify active descriptions on its existing dialog, including orderly handling of overlapping offers, cancellation and dialog loss.

## What Changes

- Prepare and send offered or offerless re-INVITE, and expose independently owned active descriptions.
- Let the application control inbound provisional and final responses or supply an answer or fresh local offer for automatic success.
- Serialize outstanding exchanges and implement outcome-specific collision, retry and cancellation behavior.
- Keep successful ACK, response replay and target refresh scoped to each re-INVITE and the established dialog.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-invite-sessions` adds requirements 11 and 39–50 from `handoff/openspec/specs/sip-invite-sessions/spec.md`, including full Pion SDP exchange acceptance and modification timeout.

## Impact

The `invite` package gains established-dialog modification controls. The root dialog and transaction layer supplies request preparation, target refresh, owned response headers, exact replay and cancellation admission. The change retains Pion SDP v3.0.20 and the Go baseline. Reliable provisional responses, UPDATE and session refresh remain in their later changes.
