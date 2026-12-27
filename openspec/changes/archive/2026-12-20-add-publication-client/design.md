## Context

PUBLISH carries package state to a compositor without establishing a SIP dialog. An opaque entity tag identifies the resource publication across unrelated native transactions. The native endpoint already supports bounded out-of-dialog requests and an exact prepared-message ownership contract.

## Goals / Non-Goals

Implement publication requirements 1–21. This change keeps one outstanding operation per client. The caller coordinates multiple clients targeting the same Request-URI. Queue admission, Digest retry, and automatic renewal are implemented in change 65.

## Decisions

- A publication client owns independent resource, From, To, Event, route, header and preference values. PreparePublish builds a bodyless request and a typed operation draft. The draft exposes the underlying editable message and follows native reference transfer. A request submission supplies a body only for initial and modifying operations.
- Add a conditional header when dispatching, using the current usable per-client lease. Reject a conditional request without usable state. Retain the requested expiry and configured routing independently of the compositor's response. Each new preparation generates a native request identity independently of other publications.
- Protect the prepared transaction identity, logical route, Event, condition and expiry through transmit hooks. Check the encoded message for its body and Content-Type requirements. Apply a per-client Via override only to its associated native transport or UDP binding.
- A final callback delivers an independently owned received response and its wire status, or a distinguishable local error. A usable non-removal grant requires one valid opaque condition and a positive Expires no greater than the request. Anchor the lease at the local successful native write as the conservative available reference for the compositor's receipt.
- Expiration is checked on observation and conditional dispatch. A zero grant, removal, invalid successful outcome or failed condition clears the obsolete tag. Publish again only on explicit application intent.

## Risks / Trade-offs

- A mutable draft may be held across another transaction's completion. Its requested expiry and body remain independent, but dispatch always rechecks the current condition.
- Busy rejection leaves the caller's draft available. Acceptance includes pending transport resolution. Final and inline callback paths use the same once-only operation settlement.
