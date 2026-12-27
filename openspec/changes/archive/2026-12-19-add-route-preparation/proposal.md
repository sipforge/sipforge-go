# Proposal

## Why

The endpoint needs request and response destination calculations before name resolution and delivery. Routing values must remain inspectable and recoverable across strict-route preparation, and network ingress must record the observed Via source metadata before dispatch.

## What Changes

- Calculate owned SIP destination values, prepare and restore strict routes, and support explicitly enabled local hidden routes.
- Preserve the security requirement of SIPS independently of the transport preference used for inspection.
- Record the observed top Via source and calculate the immediate response flow and fallback host from a live receive context.

## Capabilities

### New Capabilities

- `sip-routing`: Calculate pre-resolution request and response destinations, prepare ordered route sets and expose observed response routing metadata.

### Modified Capabilities

None.

## Impact

Covers handoff `sip-routing` 1–14 and 29–36. Reuses existing SIP message and URI representations, transport metadata and receive lifetimes. Name resolution and stateless sending remain in their owning changes.
