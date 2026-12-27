# Design

## Context

The endpoint already registers server transactions, captures response routing, serializes callbacks and reserves counted replay storage. INVITE uses a separate state machine on those services. The wire cases follow [RFC 3261 §§17.2.1 and 17.2.3](https://www.rfc-editor.org/rfc/rfc3261.html#section-17.2) with the server updates in [RFC 6026 §§7.1 and 8.5–8.8](https://www.rfc-editor.org/rfc/rfc6026.html#section-8.5).

## Goals / Non-Goals

- Support direct INVITE registration, synchronous first feed and an ordinary default automatic 100 Trying response.
- Deliver provisional and final responses, retain exact UDP replay and process failure ACK with G, H and I.
- Preserve Accepted through L, forward 2xx from the transaction user and deliver any ACK reaching the transaction user.
- Keep CANCEL, successful ACK generation and dialog routing out of this change.

## Decisions

```go
type InviteServerOptions struct {
    EarlyResponseGuaranteed bool
    UseConfiguredTimeouts   bool
}

func (e *Endpoint) NewInviteServerTransaction(in *ReceiveContext, options InviteServerOptions, owner TransactionHandler) (*Transaction, error)
func (tx *Transaction) SendInviteResponse(ctx context.Context, out *SendContext) (TransportSendResult, bool, error)
```

Registration leaves the owned server handle in Null. The existing `FeedRequest` can feed the initial matching INVITE. It completes the Trying callback synchronously without keeping the caller's receive context. The first feed captures the existing response route and original flow. Timer L and default Timer H use 64 × T1, so reject an unrepresentable INVITE timer profile at registration. `UseConfiguredTimeouts` selects TD for H. Client configured B and UDP D from change 40 use the same endpoint profile. Append `TransactionConfirmed` to the state constants.

With the default options, prepare and admit automatic 100 Trying before invoking the first Trying owner callback. Delay the automatic response settlement event until after the Trying callback, including on an inline send. One explicit response may be accepted from the application while that automatic send is active and drains when it settles. A separate bounded queue can accept the owner's next response during a transaction callback. Avoid sending a competing early response when admission refuses it, and release queued references and contexts on cancellation or retirement. With `EarlyResponseGuaranteed`, the application assumes the 200 ms response responsibility and the transaction leaves initial Trying without an automatic response. This supports the direct handoff profile with no replay until the application supplies a response. [RFC 3261 §17.2.1](https://www.rfc-editor.org/rfc/rfc3261.html#section-17.2.1)

Use the existing response-route capture, selected transport delivery, deferred location and stream settlement. Capture frozen bytes for provisional and non-success responses on the sending flow. An explicit matching repeat can cause replay on UDP or reliable transport. Periodic replay remains limited to UDP. Explicit sends own one message reference after admission. The endpoint keeps the receive flow alive while needed. Response validation enforces the registered INVITE, Via key, Call-ID and numeric CSeq after transmit hooks. Publish the final state on reliable transport admission so an ACK cannot race a completed wire write whose settlement callback is pending. A local transport failure reports the error and keeps the existing state and deadlines. Failure alone does not remove a server transaction. [RFC 3261 §17.2.1](https://www.rfc-editor.org/rfc/rfc3261.html#section-17.2.1) · [RFC 6026 §8.8](https://www.rfc-editor.org/rfc/rfc6026.html#section-8.8)

| State | Input | Transition and ownership |
| --- | --- | --- |
| Null | First matching INVITE | Enter Trying and notify the owner. |
| Trying | Matching repeated INVITE before a response | Suppress delivery and wire output. |
| Trying or Proceeding | Sent provisional | Enter or remain Proceeding, notify the owner, and replace the frozen response. |
| Proceeding | Matching INVITE | Replay the frozen provisional without new delivery. |
| Trying or Proceeding | Sent 300–699 | Enter Completed with the final status, retain UDP bytes, and arm H and UDP G from transmission. |
| Completed | UDP G or matching repeated INVITE | Send the frozen failure. G doubles to T2 and repeated requests leave G and H unchanged. |
| Completed | Matching ACK | Enter Confirmed, stop G and H, and notify with the original final status. Arm I for UDP T4. Reliable I has no protocol wait. |
| Confirmed | Matching ACK or INVITE | Suppress the repeat without transmitting or notifying. |
| Completed | H | Retire locally with a timeout. The configured profile reports 408. The default profile preserves the final status with the timeout error. |
| Trying or Proceeding | Sent first 2xx | Enter Accepted and arm L. |
| Accepted | Owner-supplied 2xx or matching INVITE | Send owner-supplied successes. Absorb repeated INVITE. Leave L unchanged and schedule no periodic 2xx. |
| Accepted | ACK reaching the transaction | Deliver to the owner, preserving state and L. |
| Confirmed or Accepted | I or L | Remove the matching entry and notify Terminated and Destroyed with the final status. |

ACK key lookup substitutes INVITE for ACK when deriving the server key from a valid magic-cookie Via branch and sent-by. Completed and Confirmed consume matching failure ACKs. A matching ACK reaching Accepted goes to the transaction user. A successful ACK with a new branch remains available to the ordinary request path. After higher-layer association, its owner can feed it explicitly to an Accepted transaction with matching Call-ID and numeric CSeq. Unknown or differently keyed ACKs do not confirm a transaction. Preserve client and ordinary server behavior.

## Risks / Trade-offs

- Default 100 settlement and a response supplied in the Trying callback may overlap. Only one accepted response waits behind an automatic attempt, with explicit rejection and ownership for additional submissions.
- Final retransmission and ACK processing share the serialized event lane, so an ACK cannot retire the transaction while a lane-owned replay is being selected.
- Initial receive route and transport use the existing lifetime and location rules, including a retained UDP binding and same-flow stream response when available.
