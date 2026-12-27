# Proposal

## Why

INVITE signaling needs to inspect full SDP in SIP entities and prepare descriptions for later exchange state machines. The SDP boundary needs to distinguish an offerless entity from invalid or ambiguous session content.

## What Changes

- Inspect plain application/sdp and the unambiguous session part of multipart/mixed.
- Construct a plain SDP body or an appendable multipart/mixed entity with SDP first.
- Integrate the architecture's pinned Pion SDP module for full documents and verify both directions using actual serialized SIP entities.

## Capabilities

### New Capabilities

- `sip-invite-sessions` adds the session entity selection and SDP construction slice of the INVITE session contract.

### Modified Capabilities

None.

## Impact

Introduce package `invite` over the existing SIP message and multipart APIs and the pinned Pion SDP dependency. Scope covers [INVITE sessions 34–36](../../../../handoff/openspec/specs/sip-invite-sessions/spec.md#L422). Change 49 owns invitation verification and change 52 owns full exchange acceptance for requirement 39. [RFC 5621 §§4.2 and 8.2–8.4](https://www.rfc-editor.org/rfc/rfc5621.html#section-4.2) · [RFC 8866 §5](https://www.rfc-editor.org/rfc/rfc8866.html#section-5)
