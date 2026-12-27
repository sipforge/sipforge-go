# Proposal

## Why

Applications need to know which REGISTER bindings the registrar confirmed and renew those bindings before expiry. They also need to control the transport used for registration and inspect the server's service route.

## What Changes

- Expose per-binding results and the shortest confirmed interval separately from the received Contact list and response Expires.
- Support opt-in Contact markers and bounded automatic refresh with explicit scheduling status.
- Bind registration to a UDP transport, support transport-specific Via sent-by, and expose an explicitly releasable last-transport snapshot.
- Preserve Service-Route in the received response for application policy.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-registration` adds confirmed bindings, refresh and registration transport settings.

## Impact

Extend the root registration API and reuse the endpoint timer scheduler and stateful transaction transport. Scope covers [registration 25–35](../../../../handoff/openspec/specs/sip-registration/spec.md#L260). [RFC 3261 §§10.2.4 and 19.1.4](https://www.rfc-editor.org/rfc/rfc3261.html#section-10.2.4) · [RFC 3608 §6.1](https://www.rfc-editor.org/rfc/rfc3608.html#section-6.1)
