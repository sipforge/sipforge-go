# Proposal

## Why

A prepared SUBSCRIBE needs a native transaction, response and authentication handling, exact NOTIFY correlation, and branch-local expiry policy before applications can use subscription packages.

## What Changes

- Submit initial and in-dialog SUBSCRIBE and handle the initial transaction state or one authenticated continuation.
- Match, answer and consume NOTIFY by exact event identity and dialog branch.
- Establish new branches from accepted NOTIFY and maintain their independent targets, routes, grants, expiry and confirmation deadlines.
- Schedule renewal, fetch, unsubscribe and notification recovery and preserve ordinary transaction behavior on CANCEL.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-event-subscriptions` adds the subscriber state machine, dialog branch admission and lifecycle.

## Impact

Maps `handoff/openspec/specs/sip-event-subscriptions/spec.md` requirements 11–28 and 45–46. The event package coordinates existing SIP transactions, authentication continuations and endpoint timers. Notifier state and package-specific content policy follow in later changes.
