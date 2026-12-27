# Proposal

## Why

Applications that take a SIP proxy role need independent message copies and explicit forwarding decisions. Existing routing and transaction paths can carry those copies and preserve the application ownership boundary.

## What Changes

- Prepare an owned request copy with an optional replacement target, an independently owned top Via branch and the next hop budget.
- Expose the result of a zero incoming hop budget before forwarding and reuse the endpoint response path for 483.
- Prepare an owned response copy by removing exactly one logical Via. Retain the remaining route and require live transaction association for stateful forwarding.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-dialogs` adds proxy request and response preparation, forwarding eligibility and the stateful response boundary.

## Impact

Extend the root endpoint helper API and SIP message operations needed for precise Via and hop-count editing. Reuse existing send ownership, route selection and transaction matching. The application owns proxy routing policy and selects the upstream transaction for stateful response processing. Scope covers [SIP dialogs 31–38](../../../handoff/openspec/specs/sip-dialogs/spec.md#L311).
