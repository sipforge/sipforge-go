# Design

## Context

The session service manages the initial offer/answer and dialog acknowledgements. Existing root transactions own CANCEL matching and retransmission, dialog branches, non-INVITE signaling and the initial Timer M and L deadlines.

## Goals / Non-Goals

Implement end of the pending or established initial session, caller and callee release, and downstream fork handling. Redirect policy and in-dialog negotiation remain in their owning changes.

## Decisions

### Local end API and ownership

```go
func (s *Session) PrepareEnd(cause Cause) (*End, error)
func (e *End) Message() *sip.Message
func (e *End) Send(ctx context.Context) error
func (e *End) Release()

// Additional Info fields
Participating bool
LocalEnd      Cause
EndStatus     int
```

Preparation of a pending client end can return nil with success when the session must wait for a provisional response. In other states, the owned End wraps the editable request or response and claims submission on the originating session. Serialize access to the End and its borrowed message. Release an unused draft. Immediate rejection preserves the draft. An accepted delayed operation owns the stored send reference. Bound internal location and the initial write by the current non-INVITE timeout. Keep termination state and wire status independently. A zero cause selects normal local termination. Application causes used for a server refusal must be valid non-success final statuses.

Reserve a dormant BYE dialog usage before transmitting initial success or ACK. After establishment, a separate established hold keeps peer end processing available until a terminal result or endpoint shutdown. The original INVITE hold remains available through its replay duties independently of local end. Release the method-specific dialog usage, transport and any deferred draft when end processing settles. Publish local participation as ended at BYE admission or peer BYE handling while retaining Confirmed until local BYE settles.

### Cancellation and callee gating

Use the original transaction and captured wire for CANCEL. When a pending outgoing INVITE has no provisional response, stage the cause and send CANCEL using the first eligible provisional callback, including 100. If a final wins, discard the deferred action. After provisional progress, return a prepared CANCEL for explicit submission and allow the same transaction admission guard to settle a later race. The CANCEL child reports its own events and never ends the session on its response. A failed INVITE or the existing canceled INVITE deadline settles the client with the admitted local cause and the INVITE transaction status. An accepted INVITE follows normal ACK processing before a later explicit BYE.

A server in Null, Incoming or Early prepares its non-success final through the initial server transaction. Its matching-CANCEL path sends 200 and generates 487 only if the INVITE remains pending. Retain the service's transaction membership through the transaction's destruction for late CANCEL after session release. In Connecting, retain a prepared and submitted orderly BYE until matching ACK or the original 64 × T1 deadline. On ACK publish Confirmed first. At deadline send one BYE with SIP Reason cause 408 and report local timeout. Ignore edits on a canceled draft at that boundary. Acknowledgement and deadline race under the same claim.

Only confirmed dialogs claim peer BYE. A callee can receive it after transmitting 2xx while waiting for ACK. Respond with 200 through the matching server transaction, bound the response dispatch, and keep the filtered transaction owner through settlement. Stop local participation and publish Disconnected with ordinary peer cause 200. Keep pending INVITE 2xx replay active until matching ACK or its original deadline, then retire it without another state transition. If a local BYE has already been accepted, preserve that local cause and acknowledge the crossing peer request. Run state callbacks outside session state locks. [RFC 3261 §§9.1–9.2](https://www.rfc-editor.org/rfc/rfc3261.html#section-9) · [RFC 3261 §15](https://www.rfc-editor.org/rfc/rfc3261.html#section-15)

### Fork ownership and deadlines

Keep the existing successful-response dialog fork handler behavior. Add optional early fork delivery so applications can claim an early branch through the same dialog acquisition mechanism. Distinguish an application-owned branch from a library-tracked branch. Preserve the existing per-response callback for first and repeated successes with the matching dialog. A claimed branch remains independently acknowledged by its owner and cannot select or advance the primary session. An optional application branch notification alone does not create another session.

For unclaimed early branches, ensure a dialog exists under the original INVITE transaction and notify the originating session for each newly ringing tag. Preserve the first preview per branch. The first unclaimed 2xx selects the session's current dialog and normal ACK. Each subsequent unclaimed 2xx produces a branch-specific ACK and then BYE for that unwanted branch. For a late fork offer, build the rejecting answer before ACK. Keep replay under the original transaction lifetime. A claimed first ACK and its disposal BYE can complete independently under their own bounded deadlines after Timer M. Retire still-early branches on non-success final or original Timer M after the first success. Existing transaction ownership preserves that deadline and retained handles. [RFC 3261 §§13.2.2.3–13.2.2.4](https://www.rfc-editor.org/rfc/rfc3261.html#section-13.2.2.4) · [RFC 6026 §7.2](https://www.rfc-editor.org/rfc/rfc6026.html#section-7.2)

## Risks / Trade-offs

- Initial INVITE or BYE writes and receive callbacks can settle before a public send returns. Consume the selected end operation and publish acceptance before any dependent state callback.
- Explicit termination, remote BYE, endpoint close, ACK and deadline can overlap. Use one pending or admitted terminal claim per session and release handles exactly once.
- A fork receiver can retain its dialog beyond the originating transaction. Release transaction-held references and replay independently of application-held references.
