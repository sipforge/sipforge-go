# Proposal

## Why

Initial INVITE sessions now establish SIP dialogs across accepted transport profiles. Applications also need to end pending or established invitations and handle downstream branches within the original transaction and dialog deadlines.

## What Changes

- Prepare client CANCEL and server refusal for pending sessions, including deferral before any provisional response.
- Prepare local BYE, gate a callee's submitted BYE on success acknowledgement, and acknowledge a matching peer BYE.
- Preserve the local end cause separately from the transaction's received status and publish the point where local participation ends.
- Observe each relevant early branch, select the first allowed successful dialog, and acknowledge or dispose of other successful branches independently.
- Verify timeout, response and reference ownership against local SIP peers and retained handles.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-invite-sessions` adds session cancellation, established end, fork acknowledgement and early dialog retirement. The change covers requirements 13–18 and 20–22 in [the INVITE session handoff](../../../handoff/openspec/specs/sip-invite-sessions/spec.md).

## Impact

The `invite` package adds prepared end operations and local participation snapshots. The root package supplies existing CANCEL and dialog retention with optional early branch delivery and method-specific usage filtering. Redirect processing and established session modification remain in 51 and 52. This change uses the existing Go baseline and dependencies.
