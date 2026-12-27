# Proposal

## Why

An INVITE usage needs to establish peer Trickle ICE support, package receive willingness and initial SDP before it can exchange candidate updates. These decisions can differ by direction and by early dialog branch.

## What Changes

- Add per-session Trickle ICE policy and explicit endpoint advertisement on INVITE and OPTIONS.
- Prepare full or half Trickle ICE SDP using Pion media IDs, options and first-candidate placeholders.
- Track directional Recv-Info sets with initial response consistency and re-INVITE commit or rollback.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-nat-integration` adds Trickle ICE and Info Package negotiation.

## Impact

Traceability covers `handoff/openspec/specs/sip-nat-integration/spec.md` requirements 10–15. The invite usage adds per-branch negotiation and a Pion full-description helper. Packaged INFO delivery, fragments and candidate generation sequencing belong to change 59.
