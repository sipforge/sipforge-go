# SIP presence subscription package

## Why

Applications need to use the accepted PIDF and XPIDF document types with live presence subscriptions. Negotiation, delivery and state replacement must follow the existing subscription transactions and dialog ownership.

## What Changes

- Register the canonical presence event package with PIDF and XPIDF in that order.
- Expose presence subscriber and notifier usages with standards defaults, exact media negotiation and explicit application callbacks.
- Decode complete NOTIFY candidates and commit them after a successful response write.
- Build full-state NOTIFY content from notifier status and keep automatic subscription behavior on native event lanes.

## Capabilities

### Modified Capabilities

- `sip-presence` adds live presence subscription and notification behavior.
- `sip-event-subscriptions` adds ordered notification acceptance and opt-in notifier media selection and construction.

## Impact

Extends the approved presence package and the generic event framework without new dependencies. The change maps handoff presence requirements 1–22.
