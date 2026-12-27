# Design

## Context

The INVITE client retains its emitted request and flow for Timer A and failure ACK. Ordinary transactions already implement method-sensitive registration, non-INVITE timers and response replay. The INVITE server has a bounded response lane that serializes wire attempts and owner events. [RFC 3261 §§9.1–9.2](https://www.rfc-editor.org/rfc/rfc3261.html#section-9) · [RFC 4320 §4](https://www.rfc-editor.org/rfc/rfc4320.html#section-4)

## Goals / Non-Goals

Expose transaction-user preparation and submission for client CANCEL and explicit UAS response handling. Automatic session disengagement after a late success, stateful proxy cancellation and dialog policy are outside this change.

## Decisions

```go
func (tx *Transaction) PrepareCancel() (*SendContext, error)
func (tx *Transaction) StartCancel(ctx context.Context, out *SendContext, options TransactionClientOptions, owner TransactionHandler) (*Transaction, error)
func (e *Endpoint) FindCancelTarget(in *ReceiveContext) *Transaction
func (e *Endpoint) RespondToCancel(ctx context.Context, in *ReceiveContext, options StatefulResponseOptions) (TransportSendResult, bool, error)
```

`PrepareCancel` borrows the outbound INVITE snapshot with a counted hold in Calling or Proceeding, copies the required wire fields and returns an owned send reference. It starts with the default Max-Forwards and carries no inherited credential fields. The original INVITE context or retained callback buffers are unnecessary once the copied request is returned. Its shared send state requires submission through `StartCancel`, including after retaining another reference.

`StartCancel` uses the client INVITE as the authority for provisional receipt, exact identity and flow. Register and claim the independent CANCEL under the endpoint lock, allowing a provisional callback to submit without waiting for its own event lane. Prevent duplicate admission, restore retry eligibility on a failed local admission or write while the target remains pending and leave the caller's reference unchanged when admission fails. Reuse the ordinary client write, retransmission and response processing with the inherited route and Via already prepared. The options for constructing a new Via and applying route transformations do not apply. Late checks after transmit hooks preserve the required CANCEL identity and reject a final already observed before wire admission. Timing and transport errors remain separate from any received SIP outcome.

A successful actual write or a matching CANCEL response that arrives before local stream settlement arms the original INVITE's cancellation deadline for 64 times its saved T1. An early matching response also leaves the admitted stream write to settle. The first transmission confirmation determines the deadline. The CANCEL transaction keeps its ordinary timers. The INVITE compares the cancellation deadline with any separate Proceeding deadline and clears both on a final. Local cancellation reports `ErrInviteCancelled` with no wire output.

`FindCancelTarget` validates the request and its numeric CSeq and acquires an owned live INVITE handle. `RespondToCancel` is explicitly invoked by the transaction user for the initial received CANCEL. It reserves admission and answers on a separate ordinary server transaction. Registered retransmissions use existing matching and replay. Retain the bounded INVITE response fields needed for 487 while pending, including its whole Via chain. Reserve storage for a new To tag before its response is admitted and preserve the most recent emitted INVITE To tag, including for a retained final. Use the response template's tag for both responses when the pending INVITE has no emitted tag. Check the agreed tags again after transmit hooks on both automatic responses.

Reserve the server-side cancellation before a new application final can be admitted. Once CANCEL's response crosses transport admission, the INVITE lane issues 487 if still pending. If an earlier application final was already admitted, observe its settlement before deciding whether 487 remains applicable. A successful earlier final wins. Each transaction owns its route, timers and write failures. Draft response construction remains available for policy checks. Server response submissions reject CANCEL authentication challenges before transport delivery.

## Risks / Trade-offs

- Pinned transports can disappear. Cancellation reports that local send failure through its own transaction and never resolves a replacement target.
- A successful INVITE can race with a CANCEL already on the wire. The INVITE final and normal acknowledgement rules govern that response.
- Server-side state retained for cancellation participates in existing resource limits and is released on final or retirement. A cancelled send does not leave a permanent slot occupied.
