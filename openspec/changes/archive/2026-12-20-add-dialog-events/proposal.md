## Why

Applications need to subscribe to dialog status and exchange RFC 4235 dialog-info on the existing event service. Dialog status needs both the handoff's first-dialog projection and the complete ordered document used to maintain a coherent view.

## What Changes

- Register the dialog event package and support forked subscriber branches through the native SIP lifecycle.
- Parse exact-sized dialog-info documents and expose a first-dialog status and separate lexical tree.
- Commit a received document after the successful NOTIFY response write.
- Provide dialog-info body construction and an application-controlled coherent view with a refresh indication for partial gaps.

## Capabilities

### New Capabilities

- `sip-dialog-events`: Dialog subscriptions, exact-length documents and application-owned RFC 4235 views.

### Modified Capabilities

- `sip-event-subscriptions`: Explicit local subscriber termination with observable terminal state and optional reporting.

## Impact

Adds the `dialogevent` package using the existing `event`, `sip`, `sipforge` and `xmltree` contracts. Maps handoff dialog event requirements 1–21 and establishes the dialog branch scenario for the later cross-package acceptance in change 70.
