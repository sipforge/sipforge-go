## Why

Applications need to exchange message-summary notifications through the existing SIP event service. The package must preserve raw envelopes and allow a notifier to reuse application-supplied content across refresh, expiry and fetch.

## What Changes

- Register message-summary with its standard duration, offered media type and fork support.
- Use native subscribers for raw NOTIFY delivery, disposition, expiry and branch lifecycle.
- Pass unsolicited out-of-dialog message-summary notifications to endpoint handlers.
- Add a notifier that owns the last prepared typed body and reuses it through ordered native confirmations.

## Capabilities

### New Capabilities

- `sip-message-waiting`: Message waiting subscriptions and application-owned raw summaries.

### Modified Capabilities

- `sip-event-subscriptions`: Opt-in unsolicited endpoint dispatch and editable media drafts with send-time admission.

## Impact

Adds `mwi` atop the current event and SIP packages. Maps handoff message waiting requirements 1–21 and event subscription requirement 47.
