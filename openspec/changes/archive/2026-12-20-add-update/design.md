# Design

## Context

Reliable INVITE and PRACK already publish independent media results on early dialogs. Ordinary dialog transactions own CSeq, request and response routing, transport deadlines and replay. Existing re-INVITE target refresh publishes Contact on a valid success.

## Goals / Non-Goals

Use the ordinary non-INVITE transaction for a separate early or confirmed UPDATE exchange. Keep media completion distinct from Contact acceptance and from confirmation of an earlier INVITE. Session timers are a separate change.

## Decisions

### Application surface

Add these session operations and the opt-in endpoint feature.

```go
func (s *Service) EnableUpdate() error
func (s *Session) PrepareUpdate(offer *sdp.SessionDescription) (*sipforge.SendContext, error)
func (s *Session) SendUpdate(ctx context.Context, out *sipforge.SendContext, options UpdateOptions) error
func (s *Session) PrepareUpdateResponse(code int, reason string, description *sdp.SessionDescription) (*sipforge.SendContext, error)
func (s *Session) SendUpdateResponse(ctx context.Context, out *sipforge.SendContext) error

type UpdateOptions struct { RetryOn491 bool }
type UpdateMode uint8 // UpdateManual (zero), UpdateAutomatic
type UpdateEvent struct {
    CSeq uint32
    Dialog sipforge.DialogKey
    Request sipforge.MessageView
    Offer *sdp.SessionDescription
}
// SessionOptions.OnUpdate func(*Session, UpdateEvent) UpdateMode
```

Advertise Allow UPDATE when the feature is enabled. Query `Dialog.RemoteCapability` to distinguish unknown, unsupported and supported peers. Originate on the current live dialog only when its peer is known to support UPDATE. An early offered UPDATE additionally waits for completed reliable INVITE offer and answer and its matching PRACK transaction. A nil offer prepares a bodyless request. The caller can replace Contact on a prepared request or response before sending. Treat all prepared messages as owned under the established send admission rules.

An admissible offered UPDATE uses the existing offer callback before response control, and `SetAnswer` stages a matching answer. A repeated offer with an identical origin and description is still answerable. Reject a changed description with a reused origin version or a regressed version. Applications supply SDP with the origin and version progression in RFC 3264 §8, including for their answers. Select automatic handling when no response policy is installed. Manual handling can send a 200, 488 with Warning, or another applicable final. A pending application answer or response is bounded and uses 504 when it cannot complete promptly.

### Exclusion and state

Use distinct outgoing and incoming UPDATE transaction slots with exact callback identity. A retransmission uses its transaction's normal replay. Reject another incoming UPDATE with 500 and randomized Retry-After before offer collision checks. Otherwise a bodyless request can succeed beside an unrelated pending offer. Offered glare against a local unanswered offer gets 491. An earlier unanswered remote offer gets 500 with Retry-After. A crossed offered re-INVITE while a local UPDATE offer is pending gets 491. Offer staging shares the existing dialogue offer state, including reliable INVITE and PRACK.

Keep old media after ordinary failure or missing SDP in a successful offered UPDATE. An offerless outgoing re-INVITE reserves its delayed remote offer until resolved. A pending offered UPDATE excludes a new outgoing re-INVITE that would solicit another offer. Bodyless UPDATE remains eligible. The transaction callback reports the wire outcome independently. A completed UPDATE leaves established or early signaling state unchanged and never triggers ACK. A final UPDATE still releases its exact operation. An optional 491 retry creates one new transaction after the random role-specific delay while the same dialog remains eligible and the change is still wanted. An incoming offer, a newer local operation or ending participation abandons the retry. [RFC 3311 §§5.1–5.3](https://www.rfc-editor.org/rfc/rfc3311.html#section-5) · [RFC 6337 §4.3](https://www.rfc-editor.org/rfc/rfc6337.html#section-4.3)

### Target publication

Use transaction-owned validated Contact candidates and the existing dialog byte budget. Publish local and remote target evidence independently from media. An admitted successful UPDATE response, a processed reliable provisional or successful INVITE response, or an exact in-dialog request proving a proposed target became reachable can complete a refresh. Preserve the target after a completed refresh even if the original re-INVITE later fails. Never change the existing route set on an in-dialog refresh. An early initial INVITE final retains its normal confirmed route set rules. Ensure a UAS that refreshed local Contact via UPDATE uses that value on its eventual INVITE success, including a success draft prepared earlier for initial INVITE or re-INVITE.

Validate actual emitted Contact and protect SIPS routing through the normal dialog guards. Apply a received reliable provisional only after the reliable session owner recognizes an admissible RSeq in order, preserving the target for a subsequent PRACK or UPDATE on that branch. Keep stable roles and per-direction ordering as requests and responses cross. [RFC 6141 §§4.4–4.9](https://www.rfc-editor.org/rfc/rfc6141.html#section-4.4)

### Terminal outcome

An UPDATE 408, 481 or client timeout ends the affected dialog and surfaces the original UPDATE outcome. Use the existing confirmed dialog BYE path, including any outstanding initial success ACK gate. An initial caller can send BYE to the exact failed early branch and keeps its INVITE transaction for other forks and late successes. An initial callee ends a pending INVITE with a normal failure response using 480. A client timeout stays local and produces no wire 408. [RFC 3311 §5.3](https://www.rfc-editor.org/rfc/rfc3311.html#section-5.3) · [RFC 3261 §15](https://www.rfc-editor.org/rfc/rfc3261.html#section-15)

## Risks / Trade-offs

- On a pending initial INVITE, a subsequent UPDATE can commit newer SDP. Its media must survive a redundant final INVITE answer and confirmation.
- Incoming UPDATE and re-INVITE can cross before automatic Trying or final publication. Reserve the exact offer and response ownership before application or transmit callbacks can reenter.
- Contact and media can have different success outcomes. Release each candidate on the matching termination path while preserving a completed refresh.
