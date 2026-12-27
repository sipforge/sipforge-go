# Design

## Context

REGISTER reuses stateful non-INVITE submission and Digest preparation. Keep the dialog registry separate from registration identity. [RFC 3261 §§10.2–10.3 and 22.2–22.3](https://www.rfc-editor.org/rfc/rfc3261.html#section-10.2)

## Goals / Non-Goals

Provide one application-owned registration client with configuration, preparation, submission, retry and local destruction. Binding grants, periodic refresh, marker matching and Service-Route remain in change 47. Registrar service and discovery policy remain application or routing-layer responsibilities.

## Decisions

```go
type RegistrationExpiry struct { Seconds uint32; Present bool }

type RegistrationClientOptions struct {
    Registrar *sip.URI
    RegistrarText []byte
    From, To sip.Header
    FromText, ToText []byte
    Contacts []sip.Header
    Expires RegistrationExpiry
    Digest *DigestClient
}

type RegistrationMode uint8 // RegistrationUpdate, RegistrationUnregister, RegistrationUnregisterAll

type RegistrationInfo struct {
    Busy, Destroyed, HasLatest bool
    LatestCSeq uint32
}

type RegistrationResult struct {
    Code int
    Reason string
    Err error
    CSeq uint32
    Response MessageView
    Contacts []sip.Header
    Expires RegistrationExpiry
    Unregister bool
}

type RegistrationSubmission struct {
    Inline bool
    Code int
    Reason string
    Err error
}

type RegistrationChallengeHandler func(*RegistrationClient, *RegistrationChallenge, *SendContext, MessageView) bool

type RegistrationSendOptions struct {
    StatelessOptions
    MaxRetransmissions int
    MaxRetries int
    OnTransaction func(*RegistrationClient, RegistrationResult)
    OnComplete func(*RegistrationClient, RegistrationResult)
    OnChallenge RegistrationChallengeHandler
}

func (e *Endpoint) NewRegistrationClient(options RegistrationClientOptions) (*RegistrationClient, error)
func (r *RegistrationClient) PrepareRegister(mode RegistrationMode) (*SendContext, error)
func (r *RegistrationClient) SetContacts(contacts ...sip.Header) error
func (r *RegistrationClient) SetExpiration(expiry RegistrationExpiry) error
func (r *RegistrationClient) SetRoutes(routes ...sip.Header) error
func (r *RegistrationClient) AddHeaders(headers ...sip.Header) error
func (r *RegistrationClient) Send(ctx context.Context, out *SendContext, options RegistrationSendOptions) (RegistrationSubmission, error)
func (r *RegistrationClient) Reserve(out *SendContext) error
func (r *RegistrationClient) CancelReservation()
func (r *RegistrationClient) Info() RegistrationInfo
func (r *RegistrationClient) IsLatest(cseq uint32) bool
func (r *RegistrationClient) Destroy(force bool) error
func (r *RegistrationClient) DestroyIfLatest(cseq uint32) error
func (c *RegistrationChallenge) Ready() <-chan struct{}
func (c *RegistrationChallenge) Resume(out *SendContext, response MessageView) error
func (c *RegistrationChallenge) Abandon() error
```

The client owns its URI and header snapshots and one stable Call-ID and local From tag. Registrar targets are bare SIP or SIPS domains. Require an untagged To and valid ordinary Contacts. A SIPS binding requires a SIPS registrar, SIPS From and To, and an all-SIPS Contact set. A SIP registrar accepts SIP and other ordinary URI forms such as mailto. Validate the actual Contact set before routing and after transmit hooks. A solitary wildcard with Expires zero is valid for both SIP and SIPS. The caller-owned Digest service may update its credentials while a challenge is deferred. [RFC 5630 §5.1.1.1](https://www.rfc-editor.org/rfc/rfc5630.html#section-5.1.1.1) · [RFC 5630 §5.2](https://www.rfc-editor.org/rfc/rfc5630.html#section-5.2)

Protect configuration updates with the client's mutex. Preserve Contact field order, parameters and pending removals across edits. Compare binding identities using the registration Contact projection used on the wire. Identify pending removals by generation. Clear only a zero-expiry binding sent by an attempt that received its matching 2xx. Take prepared snapshots independently of later configuration changes. Derive wildcard and targeted removals without changing the configured bindings. Use the existing endpoint-owned data limits to bound retained headers and unresolved removals.

Use one private prepared identity per draft and one active operation or reservation per client. Run marked drafts through the registration owner. Reject draft ownership or busy mismatches before transmission. Replacing the prepared CSeq and setting a fresh branch uses the current next sequence. Commit the sequence on the first transmit event of each new REGISTER attempt. Ordinary retransmissions remain in their transaction. A reservation invalidates the previous latest result immediately. Its submission attempt ends the reservation even if admission fails.

Use accepted stateful submission with failover disabled. Pass the caller context, selected transport, route policy and retransmission limit through the existing layer. Correlate response Call-ID and CSeq before a received final can change the registration attempt. Pre-admission errors preserve the prepared reference. Resolution failure after acceptance leaves the local error in the accepted inline summary and completes with 503. A local timeout maps to 408 with local success and no response. A received 408 retains its response. Copy returned Contact fields and read the optional response Expires without claiming binding grants.

Call the per-operation final observer with each received ordinary final before retries or terminal completion. Explicit removal uses terminal observation only. A local immediate resolution failure uses the same ordinary callback order. Borrow a live response for each callback and retain only owned metadata when a challenge is deferred. Mark a terminal operation idle before its completion callback. A callback can start a new operation after that transition.

Reuse DigestClient.HandleChallenge and its one-use continuation. Copied registration continuation values share a readiness signal and a one-use decision. Close readiness after the handler decision has been processed and publish the continuation before signaling readiness on acceptance. The registration continuation completes the operation if a consumed token fails before renewed submission. It reports cancellation with the earlier status when abandoned. A successful renewal uses the new CSeq exactly once.

A 423 with a higher minimum updates the attempted request's default and each applicable positive Contact expiry. Preserve removals and restore the strict route before retry. Retain the highest applied minimum for the operation and validate it after transmit hooks on interval and Digest follow-up requests. Explicit zero continues to remove a binding. A corrected REGISTER clears previous Digest proofs and can answer a fresh challenge with the existing Digest service. Use at most eight follow-up attempts by default. Per-send MaxRetries can set a different positive bound. [RFC 3261 §10.2.8](https://www.rfc-editor.org/rfc/rfc3261.html#section-10.2.8)

A force destroy suppresses callbacks that have yet to be claimed, ends deferred work and prevents new retries. Already accepted transaction cleanup can retain the client and operation through ordinary Go references. Destruction requires neither network traffic nor caller-managed reference counting. A retained reservation on a destroyed client may attempt only the same explicit Expires-zero deregistration. Check its zero expirations again after transmit hooks. Use the existing endpoint and transaction lifetimes for accepted wire work. Derive operation cancellation from the caller and endpoint so a deferred challenge cannot outlive both owners.

## Risks / Trade-offs

- Immediate local failure after stateful admission is an outcome of an accepted operation. Report it through both the inline summary and ordinary callbacks while keeping the caller-reference rule uniform.
- Transport and server callbacks can run before Submit returns. Publish operation ownership before passing the reference to the endpoint and complete each operation once by its identity.
- Configuration may change during a pending send. Retain the prepared state for retries and reconcile removals by generation.
