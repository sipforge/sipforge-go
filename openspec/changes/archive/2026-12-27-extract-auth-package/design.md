## Context

The accepted [authentication capability](../../../specs/sip-authentication/spec.md)
covers typed fields, Digest client and server, continuation, Bearer and AKA.
The [handoff](../../../../handoff/openspec/specs/sip-authentication/spec.md) stays
the source for the protocol scenarios. Credential and proof state depend on
SIP data. Prepared request renewal also depends on the sending owner's route
and message lifetime.

## Decisions

- `auth` owns the algorithm policy, configuration, clients, server and SIP
  header updates. It never imports `sipforge`.
- `auth.NewRequest` binds an editable standalone message. The endpoint
  integration binds the same request operations through a small internal
  type, with the stale renewal count on the existing shared send state.
  The owner validates editability before binding. Route validation and
  restoration remain local operations on the endpoint send context.
- `auth.DigestServer.Verify` consumes a borrowed message view. A compatibility
  adapter preserves the original received context passed to the existing
  endpoint credential lookup. Challenge attachment accepts an editable SIP
  response.
- Existing endpoint-facing wrappers keep the original handle and error
  contracts in this stage. Continuation and sending-owner submission remain
  in the root. Change 80b owns public caller migration and wrapper review.

## Verification

Run the existing authentication, registration and event authentication
acceptance scenarios, including strict route, stale offers, deferred challenge,
server lookup, AKA mode gating and typed Bearer replacement. Add independent
external auth package coverage for the standalone workflow. Verify the import
graph without endpoint or logging adapter dependencies.
