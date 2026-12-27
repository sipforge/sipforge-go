# Design

## Context

Compose [SIP non-INVITE transaction requirements 30–36](../../../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L333) over the existing location, routing and direct transaction APIs. Candidate iteration follows [RFC 3263 §4.3](https://www.rfc-editor.org/rfc/rfc3263.html#section-4.3) within the configured convenience profile.

## Goals / Non-Goals

- Preserve one admission boundary, one terminal callback and each attempt's independent transaction lifetime.
- Apply the approved protected-borrow rule to server transaction output and transport inspection.
- Use the existing location provider and platform resolver. Configured DNS, INVITE, dialog routing and authentication continuations belong to their owning changes.

## Decisions

### Public conveniences

`Endpoint.RespondStateful(ctx context.Context, in *ReceiveContext, code int, reason string, extra []sip.Header, body *sip.Body, options StatefulResponseOptions) (TransportSendResult, bool, error)` prepares the response from the live receive scope and registers, feeds and submits a non-INVITE server final. `StatefulResponseOptions` carries `OnEvent TransactionHandler` and `WithTransaction func(*Transaction)`. When supplied, the second function borrows the same server transaction as the event callbacks. Immediate UDP acceptance calls it before return after Trying and Completed. A caller can retain a separate owned handle explicitly. This replaces the handoff's returned bare borrow with the approved protected callback. Reuse the same copying and validation path as the stateless composite responder.

`Endpoint.SendStatefulRequest(ctx context.Context, out *SendContext, options StatefulRequestOptions, complete TransactionHandler) (*Transaction, error)` consumes one reference at admission. `StatefulRequestOptions` embeds `StatelessOptions` to reuse selected transport and TLS/routing preferences. It also carries `EnableFailover bool`, `ReturnTransaction bool`, `MaxRetransmissions int` and `PendingTransport *PendingTransportReport`. The output is nil unless the caller requests an owned transaction. An admitted operation reports a received final or a terminal local event once. A closure carries application token data. Use the existing context for cancellation of pending local work and the transaction's TD for Timer F. The helper adds no deadline or SIP cancellation request.

`Endpoint.StartClientTransaction(ctx context.Context, out *SendContext, onEvent TransactionHandler) (*Transaction, error)` is the architecture's owned-transaction entry point. It uses the same admission path with failover disabled and delivers regular transaction events. Callers that only need the terminal result can use `SendStatefulRequest` with `ReturnTransaction`.

A caller supplies a fresh zero-value `PendingTransportReport` to opt in to one request. `WithTransport(use func(*Transport)) bool` pins the active attempt's transport through its callback and returns false before a transport is active, after completion, or after `Release()`. Release detaches reporting without canceling the request. A transport cannot escape the protected scope without an explicit own hold. Duplicate report use is an admission error.

### Client attempt ownership

Validate the request and its logical route before admission. Register the first transaction and commit the prepared reference before location can deliver a result or shutdown can notify the owner. Obtain the optional owned caller handle from that registration, including when location completes later. Transaction lookup and termination remain available, and initial send admission belongs to the convenience operation. Use the existing transaction registry and location bounds. Install or clear the pending transport as the followed attempt enters or leaves active delivery. Stop reporting before the terminal callback. Keep completion callbacks free of endpoint and report locks. Observe caller cancellation through an endpoint-owned context and preserve its cause in the composed result.

An eligible retry uses the same prepared route and request values, a new branch and a new transaction. Preserve Call-ID, CSeq and method. Preserve the post-route state so strict or hidden routing cannot run a second time on an already transformed template. A counted, bounded template may be captured for eligible requests before transmission. The attempt must be safe to repeat after application transmit hooks. A one-shot writer must never run a second time through failover. Completed UDP attempts retain their own Timer K. They cannot deliver another convenience completion.

An admitted alternate keeps its event hold until the source branch's event lane is idle. After that handoff it can deliver a synchronous failure or drain pending events. Its completion may synchronously terminate the earlier branch while retaining the callback restrictions for the current transaction.

### Candidate policy

Use the ordered eligible UDP candidates in the handoff profile. A first 503 or a transport failure can advance when failover is enabled and no transaction handle is requested. Timer F or an enabled retransmission limit can advance after silence. Receipt of any provisional prevents timeout-driven failover. Other finals complete on the current attempt. Unavailable candidates can be skipped during an eligible continuation and a duplicate destination must not restart that attempt. Local request preparation errors, including a transmit veto and an application body writer error, stop candidate iteration. If no alternate can start, preserve the current attempt's eligible result. Reliable selected transports use the existing protected acquisition rules; their completion and local failures remain reportable. The profile does not install a cross-request Retry-After policy.

## Risks / Trade-offs

- A callback can start other endpoint work. Keep the current transaction's scope protected until the callback returns and prohibit synchronously waiting on the same event lane.
- A send admitted to the composed operation can fail inline while resolving, acquiring or writing. Report the local error through completion once and release the original send reference on every terminal path.
- The pending transport report exposes a protected borrow with a caller-controlled end. It keeps no packet or receive storage alive.
- When response location still depends on a deferred provider, no usable peer may be available at the provisional threshold. An accepted response already resolving or pending in its transport retains the server send reservation. If the attempt fails while the automatic Trying response remains available, its original deadline becomes eligible again. This preserves response ordering without placing a provisional behind a final.
