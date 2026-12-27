# Design

## Context

The root package owns dialog routing, INVITE transactions, exact transport replays, and endpoint deadlines. The `invite` package owns the application-visible session, initial SDP exchange, and policy for retransmitting a successful INVITE response. Package dependencies continue to point from `invite` to the root and SIP codec.

## Goals / Non-Goals

Implement the initial client and server exchange, invitation verification, and explicit session lifetime. Implement the initial timeout and post-refusal BYE paths required by 49. General end operations, competing branches beyond the selected initial success, redirects, and re-INVITE remain in their owning changes.

## Decisions

### Application API

```go
type State uint8 // Null, Calling, Incoming, Early, Connecting, Confirmed, Disconnected
type Cause struct { Code int; Reason string; Err error; Received bool }
type Info struct { State State; Role sipforge.TransactionRole; Dialog sipforge.DialogKey; Cause Cause; CSeq uint32 }
type StateEvent struct { Previous, State State; Cause Cause; Response sipforge.MessageView }
type OfferEvent struct { Description *sdp.SessionDescription; Dialog sipforge.DialogKey; CSeq uint32 }
type ExchangeResult struct { Local, Remote *sdp.SessionDescription; Err error; Preview bool }
type SessionOptions struct {
    OnState func(*Session, StateEvent)
    OnTransaction func(*Session, *sipforge.Transaction, sipforge.TransactionEvent)
    OnOffer func(*Session, *sdp.SessionDescription)
    OnOfferDetail func(*Session, OfferEvent)
    OnExchange func(*Session, ExchangeResult)
    OnACK func(*Session)
}
type ServerOptions struct {
    SessionOptions
    Dialog sipforge.ServerDialogOptions
    Languages []string
}
type ClientSendOptions struct {
    sipforge.InviteClientOptions
    TLSClientPolicy *sipforge.TLSClientPolicy
}
type VerifyOptions struct {
    SupportedOptions []string
    Languages []string
    AcceptOffer func(*sdp.SessionDescription) error
    PrepareRejection bool
}
type Verification struct { Offer *sdp.SessionDescription; Response *sipforge.SendContext }

func NewService(endpoint *sipforge.Endpoint) (*Service, error)
func (s *Service) NewClient(dialog *sipforge.Dialog, options SessionOptions) (*Session, error)
func (s *Service) NewServer(in *sipforge.ReceiveContext, options ServerOptions) (*Session, error)
func (s *Service) FindSession(dialog *sipforge.Dialog) *Session
func (s *Service) VerifyInvite(in *sipforge.ReceiveContext, options VerifyOptions) (Verification, error)

func (s *Session) Info() Info
func (s *Session) Retain() *Session
func (s *Session) Release() bool
func (s *Session) Dialog() *sipforge.Dialog
func (s *Session) PrepareInvite(offer *sdp.SessionDescription) (*sipforge.SendContext, error)
func (s *Session) SendInvite(ctx context.Context, out *sipforge.SendContext, transport *sipforge.Transport, peer netip.AddrPort, options ClientSendOptions) (sipforge.TransportSendResult, bool, error)
func (s *Session) PrepareResponse(code int, reason string, description *sdp.SessionDescription) (*sipforge.SendContext, error)
func (s *Session) SendResponse(ctx context.Context, out *sipforge.SendContext) (sipforge.TransportSendResult, bool, error)
func (s *Session) SetAnswer(answer *sdp.SessionDescription) error
func (s *Session) RejectOffer() error
func (s *Session) PrepareACK() (*sipforge.SendContext, error)
func (s *Session) SendACK(ctx context.Context, out *sipforge.SendContext) error
```

Register one service as an endpoint module with a unique per-endpoint name. The module owns orderly local cleanup on endpoint shutdown. Associate independently retained session handles by dialog identity, preserve the originating client key through establishment, and publish the selected branch for lookup. Keep session reference counts and lookup ownership atomic, protocol holds separate from application holds, and terminal state available until the final release. Callbacks borrow their session and receive arguments for the call. Supply owned SDP snapshots and invoke application code outside shared locks. Use one ordered notification lane per session and permit reentrant answer and response preparation.

### Root SIP support

Add a small opt-in replay handle for exact encoded initial success responses and ACKs. Capture the post-validation bytes under the existing endpoint replay byte budget, pin the actual UDP generation or reliable flow and peer, and release after use. Ordinary successful responses and direct ACK sends remain unchanged.

```go
type InviteReplay struct { /* endpoint-owned frozen wire and one deadline entry */ }
func (r *InviteReplay) Repeat(ctx context.Context) error
func (r *InviteReplay) After(delay time.Duration, run func()) error
func (r *InviteReplay) Release()
func (tx *Transaction) SendInviteResponseWithReplay(ctx context.Context, out *SendContext, capture func(*InviteReplay, time.Time, TransactionTimers)) (TransportSendResult, bool, error)
func (d *Dialog) SendSuccessACKWithReplay(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, done func(*SendContext, TransportSendResult)) (TransportSendResult, bool, *InviteReplay, error)
func (d *Dialog) CaptureInviteResponse(in *ReceiveContext) (*InviteResponseTemplate, error)
func (t *InviteResponseTemplate) Prepare(code int, reason string) (*SendContext, error)
func (d *Dialog) Endpoint() *Endpoint
```

Capture the initial response's owned header pattern during receipt and construct subsequent responses from that pattern. Preserve the 100 Timestamp and original To. Apply the server dialog tag and its Contact at the appropriate statuses. Later preparation requires the originating live server dialog and transaction.

The optional `DialogUsageOptions.ObserveACK` callback borrows the dialog and ACK independently of the ordinary request usage lane and can run concurrently for different ACKs. Use it to stop a pending session replay even if the INVITE transaction retired independently. This observer alone does not allocate ordinary request transactions. `TLSAcquireOptions.ReferenceIdentity` restricts reuse of an explicitly selected TLS connection to its original configured authentication identity. The route owner uses this guard when the application supplies no separate ACK TLS policy.

For reliable responses, make the frozen success available to the session before publishing the first Accepted transmit event. Acceptance stores the original transaction timer profile and time. The replay has an endpoint scheduler entry independent of the INVITE transaction timers. Its callback may rearm through the bounded scheduler. Release cancels an unclaimed callback and returns the wire and transport charge after in-flight work settles.

### Initial client and SDP exchange

Claim one initial send. Preserve prepared ownership on refusal. On accepted transport progress, publish Calling before tagged provisional Early or initial Connecting. Correlate by initial transaction and selected successful dialog. For direct success, resolve the dialog ACK's prepared next hop using the endpoint locator and the selected transport profile. Reuse an eligible live reliable flow or acquire the selected TCP/TLS candidate using the configured policy. Use the explicitly selected compatible UDP socket. The ACK method remains outside the INVITE transaction. Prepare it once per successful dialog CSeq, preserve the prepared ACK's ownership, and cache the actual submitted wire replay through the original Timer M.

Recognize an offered outgoing INVITE from its prepared session entity. Keep a tagged provisional answer as a preview. A successful response for that branch commits the first answer without a second exchange, even when it contains a different valid description. Successful ACK to an offered INVITE carries no SDP. An unsuccessful final carries no negotiated answer, and disconnects through the normal transaction result. Require answer media type, order, protocol and timing to match the offer before committing media. Check the encoded session entity before accepting any initial transmit so that edits by application hooks cannot silently change the negotiation. [RFC 3261 §13.2.1](https://www.rfc-editor.org/rfc/rfc3261.html#section-13.2.1) · [RFC 6337 §3.1.1](https://www.rfc-editor.org/rfc/rfc6337.html#section-3.1.1) · [RFC 3264 §6](https://www.rfc-editor.org/rfc/rfc3264.html#section-6)

For an offerless request, ordinary provisional responses do not establish an offer. On matching success, publish Connecting and provide the owned remote offer once through the richer callback or the basic callback. An answer must be available before ACK. Delegate acknowledgement if OnACK is set. Otherwise submit once an answer is supplied. Provide an explicit rejection operation that builds a complete answer with a distinct local origin, the offer's timing and media order, and zero ports, then submits BYE immediately after successful ACK admission. Keep the saved ACK for matching repeats through M.

### Initial server and timeout paths

Use the existing initial INVITE transaction and server dialog with explicit first-response ownership. Keep session state Null at feed and while preparing responses. Introduce Incoming on the first 100 and before the first tagged provisional if needed. Publish Connecting on success and Disconnected on local non-success final. Do not generate intermediate provisionals in the explicit profile.

Inspect the request once. For an offered INVITE, let the application select a local answer, repeat an ordinary provisional preview in final 2xx, and require a bodyless success ACK. For an offerless INVITE, require the local offer in final 2xx and complete the exchange with the answer in its matching ACK.

Arm a session repeat for T1 from the captured initial 2xx admission. Double intervals up to T2 on both transport classes. End at the fixed 64 times T1 deadline, independently of Timer L cleanup. A matching ACK retires replay without altering L. Recheck session and timer identity before replay or timeout claims. At the initial timeout, begin BYE with a Reason carrying SIP cause 408, retain Connecting until the operation ends and report a local 408. Use the current non-INVITE timeout to bound destination lookup and the initial write. After the write the BYE transaction owns its protocol deadline. An ACK received after the initial timeout claim neither confirms nor restarts retransmission. The case contributes to requirement 11, whose full initial and modification acceptance remains in 52.

### Initial verification

Examine the complete Require values against supported option tags before content checks. For an unsupported required option, prepare a 420 with all unknown options across bounded Unsupported rows on request. Evaluate top-level and mixed part metadata using the same body selector for verification and server session creation. Ignore unsupported optional parts, and report unsupported required media, disposition, encoding, or language using 415 and the corresponding Accept fields. Treat identity as the supported encoding. The supplied language preference restricts accepted language tags. Provide a 488 for valid media rejected by the application's synchronous offer check and attach an explanatory Warning. Return errors and a prepared response independently of sending. [RFC 3261 §§8.2.2.3 and 8.2.3](https://www.rfc-editor.org/rfc/rfc3261.html#section-8.2.2.3) · [RFC 5621 §8.4](https://www.rfc-editor.org/rfc/rfc5621.html#section-8.4)

## Risks / Trade-offs

- Reliable acceptance and local completion can overlap with ACK receipt. Deliver Connecting before applying the matched ACK, and protect replay and transition claims with the session owner.
- BYE for a refused offer or missing ACK uses the existing confirmed dialog request path. It leaves the general end operation and fork management to the next change.
- A session-only timer may outlive Timer L's transaction record, so it only uses frozen transport storage and an immutable original deadline.
