# Proposal

## Why

Event packages need a client that can originate PUBLISH and maintain the condition for one resource independently of SIP dialogs and unrelated publications.

## What Changes

- Prepare editable out-of-dialog PUBLISH requests for initial publication, modification, refresh and removal.
- Apply the selected publication's current entity tag only when submitting a conditional request.
- Observe native final and local outcomes and keep only usable grants. Expose configured routes, headers, expiry and transport-specific Via overrides.

## Capabilities

### New Capabilities

- `sip-event-publication` defines the publication client, its request and response rules, and its conditional lease.

### Modified Capabilities

## Impact

Maps `handoff/openspec/specs/sip-event-publication/spec.md` requirements 1–21 to the event package and native non-INVITE request machinery. Queueing, authenticated continuation and scheduled renewal follow in change 65.
