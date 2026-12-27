## Why

MESSAGE applications need to use the ordinary SIP request, dialog and transaction contracts for text, CPIM and composition bodies while retaining control of delivery policy.

## What Changes

- Verify independent and in-dialog MESSAGE through native request paths and response handling.
- Omit the dialog Contact on an ordinary MESSAGE draft, as required for this method.
- Exercise application handler registration, unsupported media and duplicate suppression on the wire.
- Document and test application-controlled delivery interpretation, expiration, serialization, size and composition rejection.

## Capabilities

### New Capabilities

- `sip-message-requests`: SIP MESSAGE exchanges and their application boundary.

### Modified Capabilities

- `sip-dialogs`: Ordinary in-dialog MESSAGE preparation omits Contact while retaining normal dialog association.

## Impact

Uses the existing endpoint, dialog, non-INVITE and SIP body APIs. Maps all seventeen MESSAGE handoff requirements. Existing modules and prepared-send ownership remain applicable.
