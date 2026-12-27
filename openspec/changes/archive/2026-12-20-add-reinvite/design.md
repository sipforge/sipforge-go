# Design

## Context

The session service manages established state, initial offer and answer, branch-specific acknowledgements and BYE. Re-INVITE uses ordinary in-dialog transactions but needs a separate exchange owner independent of the initial signaling state.

## Goals / Non-Goals

Implement the offered and offerless re-INVITE exchange, target refresh, overlap and single 491 retry, cancellation before or after execution and dialog loss. Reliable provisional responses, UPDATE and session refresh remain in their own changes.

## Decisions

### Application surface

```go
type ReinviteMode uint8 // ReinviteManual (zero), ReinviteAutomatic
type ReinviteEvent struct {
    CSeq    uint32
    Request sipforge.MessageView
    Offer   *sdp.SessionDescription
}
type ReinviteOptions struct { RetryOn491 bool }

func (s *Session) Descriptions() (local, remote *sdp.SessionDescription)
func (s *Session) PrepareReinvite(offer *sdp.SessionDescription) (*sipforge.SendContext, error)
func (s *Session) SendReinvite(ctx context.Context, out *sipforge.SendContext, options ReinviteOptions) error
func (s *Session) PrepareReinviteResponse(code int, reason string, description *sdp.SessionDescription) (*sipforge.SendContext, error)
func (s *Session) SendReinviteResponse(ctx context.Context, out *sipforge.SendContext) error
func (s *Session) MarkReinviteExecuted() error
func (s *Session) PrepareCancelReinvite() (*sipforge.SendContext, error)
func (s *Session) SendCancelReinvite(ctx context.Context, out *sipforge.SendContext) error

// Additions to SessionOptions
OnReinvite         func(*Session, ReinviteEvent) ReinviteMode
LocalReinviteOffer func(*Session, ReinviteEvent) (*sdp.SessionDescription, error)
```

Preparation returns an owned send without reserving a new attempt. A nil outbound offer prepares an offerless request. A nil response description can use the staged answer or the selected local offer. Accepted sends transfer one reference. Rejected sends preserve ownership. SetAnswer applies to the matching pending remote offer, including an offerless outbound modification's response. Descriptions copies the current committed pair. OnReinvite runs after the offered request's offer notification. Manual mode permits application responses. Automatic mode sends success as soon as the staged compatible answer is available. If absent, keep the exchange pending for a later answer. For an offerless request, LocalReinviteOffer can choose the local offer. The active local description is the default. Do not send an incoming-offer callback for the bodyless request.

### Exchange ownership and route

Track one unsettled modification exchange and separately retain successful-response and ACK replay by exact dialog and CSeq. Do not re-publish initial-session state events. Reuse normal dialog route, CSeq and contact validation on send. Apply target refresh only on accepted 2xx for this ordinary-response profile. Leave ordered routes and parties unchanged. Stage preview, offer, answer and executed state separately from the active pair. Commit only a successful compatible exchange, with ACK answer for a delayed offer. Bodyless success ACK follows a request with an offer. Preserve a matching first ordinary provisional answer for the exchange. A failed modification keeps the active pair. [RFC 3261 §14](https://www.rfc-editor.org/rfc/rfc3261.html#section-14) · [RFC 6141 §§4.6–4.7](https://www.rfc-editor.org/rfc/rfc6141.html#section-4.6)

Commit an advertised local Contact with the corresponding successful target refresh so future requests and responses keep that location. Require a valid Contact for emitted managed 2xx. A received 2xx with missing or unusable Contact is still acknowledged using the current dialog target. Keep the existing TLS policy for its original reference authority or an explicitly matching new reference authority. When the authority changes, evaluate a new route against its own identity.

Reuse the endpoint's bounded replay and timer storage. A server caches the exact success and repeats it using T1, doubling up to T2 and stopping at matching ACK or original 64 × T1. A successful modification does not alter the initial session timer. At unacknowledged expiry terminate with BYE when the session still exists and the applicable target-refresh exception has not submitted a newer re-INVITE. Successful ACK replay through original M uses exact wire bytes and CSeq. A failed final ACK is transaction-owned. A received 481 or 408, or local INVITE timeout, ends the established session by BYE after any failure ACK. Preserve its final cause separately from the BYE outcome. [RFC 3261 §§12.2.1.2 and 14.2](https://www.rfc-editor.org/rfc/rfc3261.html#section-12.2.1.2) · [RFC 6141 §5.4](https://www.rfc-editor.org/rfc/rfc6141.html#section-5.4)

### Overlap, cancellation and retry

Reject local preparation and admission while an incoming or outgoing INVITE exchange remains outstanding. Respond 491 to a crossing inbound INVITE while the outgoing INVITE is pending. Respond 500 with randomized Retry-After of 0 through 10 seconds for a higher-sequence incoming INVITE before the earlier inbound final. Preserve the earlier exchange. When RetryOn491 is enabled, schedule a single new attempt with the same desired offer and Contact if the session and slot still permit it. Use 10 ms units in the inclusive ranges 2.1–4 seconds for a Call-ID creator and 0–2 seconds for the other role. A concurrent end or modification invalidates the retry.

A local INVITE also waits for the matching ACK of a completed inbound exchange or for its deadline. Exact success ACK lifts this gate immediately even as Timer L continues. A newer refresh accepted under RFC 6141 can supersede an older missing ACK. An inbound modification crossing the initial success ACK or a delayed-answer ACK receives 491 while the dialog remains live. Reserve the managed exchange and matching CANCEL registration before publishing automatic Trying. [RFC 5407 §3.1.5](https://www.rfc-editor.org/rfc/rfc5407.html#section-3.1.5)

Cancellation is separate from BYE. Defer an outgoing CANCEL before provisional progress, or prepare it after progress using the captured INVITE. Keep prior media on 487. For incoming cancellation, make the transaction's executed claim explicit before an application relies on the proposed change. Matching CANCEL returns 200. If it wins before execution, return 487; otherwise send the staged success and keep an already sent 2xx intact. [RFC 3261 §§9.2 and 14](https://www.rfc-editor.org/rfc/rfc3261.html#section-9.2) · [RFC 6141 §3.8](https://www.rfc-editor.org/rfc/rfc6141.html#section-3.8)

After BYE, settle any pending inbound modification with its applicable final and allow already admitted finals and ACK replay to finish independently. An outgoing modification that reached provisional progress retires within a bounded end-of-participation window when the peer sends no final. A valid late 2xx is acknowledged with no late media commit. If a local BYE is still waiting for admission when a dialog-loss final arrives, preserve the original cause and send a replacement BYE if that pending send is refused. [RFC 3261 §15.1.2](https://www.rfc-editor.org/rfc/rfc3261.html#section-15.1.2) · [RFC 5407 §3.2.3](https://www.rfc-editor.org/rfc/rfc5407.html#section-3.2.3)

## Risks / Trade-offs

- The initial and any modification transaction can coexist during wire replay. Track matching events using the full dialog key and exact CSeq, and avoid settling a different exchange on a duplicate.
- The application can call SetAnswer or submit a response from its callback. Capture owned headers before leaving the receive scope and keep application callbacks outside state locks.
- Closing a session or claiming BYE invalidates future modification, retry and late media commits even if a transport callback is already pending.
