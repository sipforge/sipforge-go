# Proposal

## Why

The subscription service can receive and originate subscriptions, but applications still need a native notifier usage to accept a subscription, deliver package state, and coordinate refresh and termination.

## What Changes

- Allocate notifier usages on server dialogs with counted initial grants and explicit package admission.
- Prepare and submit NOTIFY on the same dialog, including early delivery, body negotiation and independent transaction feedback.
- Commit refreshes on their successful native response and release staged confirmations in order. Handle fetch, unsubscribe, expiry and mandatory removal.
- Preserve other dialog users and retain subscription state and module data for inspection after protocol termination.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-event-subscriptions` adds notifier allocation, response and notification handling, expiry and lifetime rules.

## Impact

Maps `handoff/openspec/specs/sip-event-subscriptions/spec.md` requirements 5, 7, 10, 29–44 and 48. Extends the existing event service and native dialog transaction paths. GRUU is provided as an application-supplied local Contact. This change uses no new dependencies.
