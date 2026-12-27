# Proposal

## Why

Applications with an established Trickle ICE exchange need to supplement their full descriptions over the SIP dialog. Candidate propagation needs exact branch, generation and transaction lifetimes so it can work during early progress and scheduled session refresh.

## What Changes

- Expose ordinary in-dialog INFO request, response and outcome handling through the INVITE usage.
- Add Trickle ICE package framing, early readiness and unreliable provisional replay, scoped candidate fragments and per-agent serialization.
- Carry same-generation reported candidates into later full descriptions, including timer-driven re-INVITE with Pion SDP.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-nat-integration` adds Trickle ICE INFO carriage, readiness and generation state.
- `sip-invite-extensions` adds the full Pion SDP contract for scheduled re-INVITE with ordinary media and active trickling.

## Impact

Traceability covers `handoff/openspec/specs/sip-nat-integration/spec.md` requirements 16–31 and `handoff/openspec/specs/sip-invite-extensions/spec.md` requirement 56. The INVITE usage reuses dialog and non-INVITE transaction APIs and Pion SDP. The application owns ICE connectivity, gathering and media I/O.
