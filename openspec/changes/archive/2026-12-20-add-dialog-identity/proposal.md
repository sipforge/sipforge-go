# Proposal

## Why

The INVITE transaction supplies responses and owns its timers. A SIP dialog needs independent identity, routing and lifetime so provisional and forked responses can establish different peer branches.

## What Changes

- Add endpoint-owned dialog identity and lookup by Call-ID, local tag and remote tag, with owned snapshots and scoped access.
- Prepare client dialog INVITEs and learn early and confirmed branches from matched responses. Preserve initial routes until establishment and preserve branch sequence state through confirmation.
- Establish server-side dialog identity and routing from an initial INVITE. Associate the dialog with its receive context and transaction, and prepare the initial successful response.
- Retain associated dialogs through pending transaction cleanup and release their registry entries after the last hold drains.

## Capabilities

### New Capabilities

- `sip-dialogs` defines dialog identity, initial INVITE establishment, routing snapshots and ownership.

### Modified Capabilities

None.

## Impact

Add the first dialog contract in the root package. This change covers [SIP dialogs 1–11 and 23–24](../../../../handoff/openspec/specs/sip-dialogs/spec.md#L9). Usage dispatch, in-dialog transaction submission and target refresh have separate changes.
