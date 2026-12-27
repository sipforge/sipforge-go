## Why

Applications need to replace a selected INVITE dialog during attended transfer. They need a guarded identity check, a way to prepare the replacement INVITE from an approved SIP URI, and control of policy and ordered call changes.

## What Changes

- Advertise Replaces and add counted header construction, parsing and validation.
- Expose guarded matching for eligible INVITE dialogs with defined outcomes for malformed, ambiguous, early and terminated identities.
- Map Replaces and applicable Require URI fields into both supported initial INVITE preparation paths and guard the final outgoing encoding.
- Verify application authorization and new INVITE success before the original BYE or CANCEL.
- Apply ADR 0003 to activation, routing refusal and native transaction observations.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-transfer` adds Replaces field and attended transfer behavior.
- `sip-dialogs` adds guarded replacement identity lookup while preserving existing dialog dispatch.

## Impact

Adds SIP field operations, endpoint extension activation and verification, and initial INVITE URI handling. Maps transfer handoff 24–37. Policy, media and the choice to perform replacement stay with the application.
