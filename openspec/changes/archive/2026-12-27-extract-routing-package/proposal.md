## Why

Request and response next-hop policy lives beside endpoint-specific socket
and send ownership. Public routing functions make the policy usable with
SIP messages and transport metadata alone.

## What Changes

- Extract URI destination, first Route selection, hidden and strict route
  planning, outbound transport validation and Via response target selection
  into `routing`.
- Introduce the `transport` metadata types used by these operations.
- Keep live socket admission, message edits and restoration tokens at the
  endpoint send and receive boundaries.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-routing` adds standalone Go route planning.

## Impact

Adds public routing and transport metadata packages. The root aliases and
endpoint operations preserve existing callers during migration. The
subsequent location extraction moves resolver policy.
