## Why

Established recording dialogs need to accept and deliver metadata independently of initial establishment while preserving SIP transaction and SDP ownership.

## What Changes

- Add metadata document and snapshot request helpers for application-managed recording state.
- Verify recording metadata on native UPDATE and re-INVITE with independently configurable label checks.
- Notify once at the approved native acceptance boundary and preserve transaction replay.
- Support metadata-only and combined updates, including offerless re-INVITE with ACK or reliable provisional offer and PRACK.
- Leave metadata identity, baseline, merging and snapshot delivery decisions with the application.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-session-recording` adds in-dialog metadata signaling and recovery.

## Impact

Maps recording handoff requirements 20–33 and the recording UPDATE and re-INVITE scenario from requirement 12. Reuses native dialog admission, offer and answer, response completion and replay. Recording updates use the existing endpoint-local logging owners.
