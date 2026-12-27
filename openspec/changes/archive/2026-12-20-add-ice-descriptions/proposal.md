# Proposal

## Why

Applications that perform ICE need to carry full SDP through both INVITE roles and interpret each section's effective credentials. Scope changes, mismatch and ordinary SDP fallback also need consistent handling at the media application boundary.

## What Changes

- Verify full Pion SDP ICE carriage over actual SIP offer and answer messages in both roles.
- Expose per-section ICE credentials, candidates and completion from full descriptions.
- Provide answer fallback and generation comparison for application media policy.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-nat-integration` adds full SDP ICE interoperability, effective credentials, fallback and restart comparison.

## Impact

Traceability covers `handoff/openspec/specs/sip-nat-integration/spec.md` requirements 6–9. The invite package uses the existing Pion SDP dependency and full SIP body path. Applications provide external candidate results and choose ICE use. Trickle signaling, connectivity checks and STUN or TURN exchanges belong outside this change.
