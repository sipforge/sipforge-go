# Design

## Context

The existing transaction service provides admission, branch lookup, a serialized event lane, timer ownership and counted replay. The INVITE client uses those services and its own state and deadlines. The client follows [RFC 3261 §17.1.1](https://www.rfc-editor.org/rfc/rfc3261.html#section-17.1.1) with [RFC 6026 §§7.2 and 8.4](https://www.rfc-editor.org/rfc/rfc6026.html#section-8.4).

## Goals / Non-Goals

- Send an owned prepared INVITE over a selected UDP, TCP or TLS transport and expose the existing transaction event shape.
- Implement client Timers A, B, D and M, control periodic retransmission and allow a positive Proceeding deadline.
- Prepare and send non-success ACK from the actual original wire identity and credentials.
- Leave server INVITE, CANCEL, 2xx ACK, automatic routing retries and dialog policy for their owning changes.

## Decisions

```go
type InviteClientOptions struct {
    OnResponse          func(*Transaction, *ReceiveContext)
    EnableHiddenRoutes  bool
    DisableRPort        bool
    UseConfiguredTimeouts bool
}

func (e *Endpoint) NewInviteClientTransaction(out *SendContext, owner TransactionHandler) (*Transaction, error)
func (tx *Transaction) SendInvite(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, options InviteClientOptions) (TransportSendResult, bool, error)
func (tx *Transaction) StopInviteRetransmissions() error
func (tx *Transaction) SetInviteProceedingTimeout(delay time.Duration) error
func (e *Endpoint) NewInviteFailureACK(sent *sip.Message, failure MessageView) (*SendContext, error)
```

Add `TransactionAccepted` after existing enum members. Registration obtains an owned handle in Null without taking the prepared message. Initial send reuses the ordinary direct client's route setup, transport and Via generation. A rejected send leaves the reference with the caller. Acceptance passes the request to the transport and starts the client deadlines, including for a queued stream write. Use an owned pending-send context and the existing lane for asynchronous error settlement. Branch and CSeq method match response dispatch. Permit INVITE on the client response path without registering INVITE requests as non-INVITE servers.

| State | Input | Transition and ownership |
| --- | --- | --- |
| Null | Initial request admitted | Enter Calling and notify one transmit event. Retain the actual encoded request and pinned transport for later failure ACK. |
| Calling | Timer A on UDP | Replay the frozen wire and double the interval without a T2 cap. Reliable transports schedule no A. |
| Calling | B expires | Retire with local 408 and the transaction timeout cause without generating a request or response. |
| Calling or Proceeding | Matching provisional | Enter or remain Proceeding, stop A and B on first provisional, publish the state, then call the response handler before the owner. |
| Proceeding | Additional timeout expires | Retire with a local 408. An accepted matching final cancels that deadline. |
| Calling or Proceeding | Matching 300–699 | Enter Completed with the failure status and D deadline. Submit the transaction ACK on the original peer and transport and notify the response handler before the owner. Surface synchronous ACK preparation or submission failure with the matched final notification. |
| Completed | Matching repeated 300–699 | Replay the frozen ACK. Keep the original deadline and final status. |
| Calling or Proceeding | Matching 2xx | Enter Accepted and arm M. Deliver the success, release the initial replay and leave success acknowledgement to the transaction user. |
| Accepted | Matching 2xx before M | Publish the latest successful status and deliver the response, including forked tags. Keep the original M deadline. |
| Completed or Accepted | D or M expires | Retire the matching identity. Notify Terminated and Destroyed with the final status. |

The default B and M intervals are 64 × T1. Default UDP D is 32 seconds. Reliable D has no protocol wait. Explicit `UseConfiguredTimeouts` selects TD for B and UDP D and preserves M at 64 × T1. The server half of the separately mapped configured profile stays in change 41. Reject an INVITE client timer profile whose 64 × T1 is unrepresentable before consuming the send. Timer A doubles safely before B and never wraps. Suppression leaves the original Calling deadline intact. The optional Proceeding timeout is replaceable while Proceeding and is measured from the call. Timer mutation shares the endpoint mutex with scheduling and does not invoke owner callbacks under that lock.

The transaction reuses the buffered final transmitted INVITE for failure ACK construction. Build from the RFC identity, exactly the first logical Via, ordered Route fields and the original Authorization and Proxy-Authorization rows. Use To from the matching failure, ACK as both methods and the original numeric CSeq. Copy or supply the normal Max-Forwards field and use an empty body. The public builder returns one independent unsent reference. For automatic transmission, freeze counted ACK bytes and use the original pinned transport and peer. Pending stream ACK delivery retains its own replay reference through settlement even when reliable D immediately retires the transaction. Replays use transport delivery without reapplying message hooks. Charge retained encoded bytes to the existing replay limit. If first ACK preparation fails, preserve the original INVITE until retirement or a later successful ACK preparation.

## Risks / Trade-offs

- The original INVITE consumes replay capacity on reliable transports because failure ACK must copy actually transmitted values after the transmit hooks.
- App callbacks observe the committed state, serialize on the transaction lane and borrow the receive context only during their call.
- Arm and cancel retirement without replacing final statuses, and reject late matching successes after the original Timer M deadline.
