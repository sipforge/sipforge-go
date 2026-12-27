## Why

Applications need to issue and accept SIP REFER and track the implicit result subscription independently of the referred action and original call.

## What Changes

- Register REFER and its implicit refer event package.
- Prepare REFER using a new dialog for GRUU peers and an explicitly selected legacy reuse path otherwise.
- Validate Refer-To and Target-Dialog and preserve application ownership of authorization and action.
- Reuse native subscription handling for early reports, forks, refresh and termination, with REFER-specific identity and duration contracts.
- Supply typed creation and inspection of SIP status fragments through NOTIFY.

## Capabilities

### New Capabilities

- `sip-transfer`: REFER and its implicit result subscription.

### Modified Capabilities

- `sip-event-subscriptions`: Seed a native subscription with REFER and restrict initial refer SUBSCRIBE.
- `sip-dialogs`: Native initial REFER dispatch and notifier dialog setup.

## Impact

Adds `transfer` and focused native REFER entry points on top of existing dialog, transaction and event contracts. Maps transfer handoff 1–23 and 38. Replaces, explicit subscription extensions and application action execution remain separate.
