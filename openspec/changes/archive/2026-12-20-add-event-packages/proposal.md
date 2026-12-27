# Proposal

## Why

SIP event consumers and providers need a shared registry and consistent header fields before subscribing or creating notifier usages.

## What Changes

- Register independent endpoint event packages, reject duplicates and expose the notifier advertisement.
- Provide typed Event, Allow-Events and Subscription-State headers.
- Expose application-controlled initial SUBSCRIBE admission with ordinary refusal for missing or unsupported events.
- Create a subscriber in Null and prepare a caller-owned SUBSCRIBE with its identity, stored interval and package headers.

## Capabilities

### New Capabilities

- `sip-event-subscriptions` defines event package registration, initial request admission and subscriber preparation.

### Modified Capabilities

## Impact

Adds package `event` and typed fields in `sip`, reusing the endpoint capability lists and dialog preparation. The change maps `handoff/openspec/specs/sip-event-subscriptions/spec.md` requirements 1–4, 6 and 8–9. Transaction-driven subscription and notifier state follow in changes 62 and 63.
