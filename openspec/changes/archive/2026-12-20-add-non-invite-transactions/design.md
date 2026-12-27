# Design

## Context

Implement [SIP non-INVITE transaction requirements 12–29](../../../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L126). Reuse the registry and callback lanes from 33 and the prepared transport primitives from 32. Follow [RFC 3261 §17.1.2.2 and §17.2.2](https://www.rfc-editor.org/rfc/rfc3261.html#section-17.1.2.2), [verified erratum 1470](https://www.rfc-editor.org/errata/eid1470), [RFC 4320 §4](https://www.rfc-editor.org/rfc/rfc4320.html#section-4) and [RFC 6026 §8.8](https://www.rfc-editor.org/rfc/rfc6026.html#section-8.8).

## Goals / Non-Goals

- Drive directly created non-INVITE client and server transactions on UDP and reliable streams.
- Preserve on-wire identities and replay bytes, response ordering, local outcome and ownership.
- Keep stateful convenience, transaction failover and INVITE behavior in their roadmap changes.

## Decisions

### Public configuration and methods

`TransactionTimers` has `T1, T2, T4, TD time.Duration`. `Config.TransactionTimers` supplies startup values and `Endpoint.TransactionTimers()` returns their current snapshot. `Endpoint.SetTransactionTimers(update TransactionTimers) error` applies nonzero valid durations while the endpoint is live. Defaults are 500 ms, 4 s, 5 s and 32 s. Require T1 at most T2 and checked arithmetic for timer schedules. A newly registered transaction captures its profile. `EndpointLimits.TransactionReplayBytes` defaults to 8 MiB of independently owned replay storage.

`TransactionClientOptions` carries `OnResponse func(*Transaction, *ReceiveContext)`, `MaxRetransmissions int` with zero unlimited, `EnableHiddenRoutes bool` and `DisableRPort bool`. `Transaction.SendRequest(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, options TransactionClientOptions) (TransportSendResult, bool, error)` uses a concrete selected route. It prepares routing as needed, fills Via using the branch committed by transaction registration and validates the final method, sequence and branch after transmit hooks. The caller supplies the concrete peer and transport. An eligible reliable stream can use its own peer. Stateful convenience location and candidate selection follow in 35.

`Transaction.SendResponse(ctx context.Context, out *SendContext) (TransportSendResult, bool, error)` submits a prepared response for a Trying or Proceeding server. It validates response identity, uses the route captured during the first input, and keeps accepted references through pending work. An owner can request a response from its receive or state callback. A synchronous send on the same busy lane is queued as one pending send. The callback must return for that send to advance. Supplying another final after Completed is rejected with caller ownership intact. The optional raw transport count is a local outcome, and `TransactionEvent.Err` carries an accepted transport failure when applicable.

Add `TransactionCalling`, `TransactionProceeding` and `TransactionCompleted` to the state enum. Add event kinds `TransactionTransmit`, `TransactionProtocolTimer` and `TransactionTransportFailure`. Preserve existing state constants and event meanings. Application callbacks run outside endpoint locks. The response callback borrows the matched receive context and transaction before the corresponding owner event. The owner still sees the associated input in both callbacks.

### Initial transmission and storage

Continue the prepared transport path and its pre-encoding and encoded module hooks. Add an internal post-mutation check and counted-wire capture before network commitment. Do not retain wire from rejected attempts. Replays use the exact frozen bytes and retained transport plus peer. Replay bypasses structured hooks and application body writers. Scope UDP to the actual bound socket and reject a replaced socket. A reliable provisional replay uses the incoming stream. A duplicate during a pending newer response awaits the reliable settlement so an older 100 cannot be queued behind a final. Count replay bytes independently from encoding storage and keep the charge until any pending raw replay settles. Drop unused client replay when the final arrives. Setup or rejection leaves an unsent caller reference intact. Once the lower transport accepts, it owns one submitted reference.

A client holds the event lane through initial admission, enters Calling when its transport accepts the request, and then enables matched receive processing. Transport completion can race with received responses. Queue the terminal send outcome if it arrives during the claimed lane and reconcile it without losing a successful matching final. A transport failure before a final retires the active client with an error. Start F at accepted initial send and E for UDP only. Retirement or a matched final cancels any queued initial write. Later client protocol timers and replay have endpoint-owned lifetime, independent of the subject call's context.

On first server feed, capture an owned response route before the request scope ends. For an eligible immediate route retain the original socket or reliable stream. For a UDP host route keep its owned target and use the accepted location path. Prepare the minimal automatic Trying response using the existing response constructor from the initial request. A synthetic descriptor with no network route remains usable for index-only state observation. A real network transaction uses its captured route for explicit and automatic responses. An early caller-supplied UDP 100 may wait in one owned slot until the threshold. A final before that deadline cancels the unsent provisional. Reliable 100 may be sent earlier. A rejected or superseded queued message must release its accepted reference.

### State and timer transitions

Use the existing timer scheduler and transaction event claim. Maintain absolute protocol deadlines and a pending occurrence for the earliest active deadline. Claim each callback against its generation. On a busy transaction lane mark the due event and return the shared scheduler worker. Process due work when releasing the lane. A local termination, endpoint close or final transition disarms ineligible protocol deadlines. Timer scheduling failure retires an accepted operation with a local capacity outcome. Keep explicit local retirement and protocol cleanup distinct.

| Role and phase | Input | State and effects |
| --- | --- | --- |
| Client Null | Accepted initial send | Calling, transmit event, fixed F at TD, E at T1 for UDP |
| Client Calling or Proceeding | Matching provisional | Response callback, then Proceeding event. Keep F. Leave current E deadline and use T2 when next E fires in Proceeding. |
| Client Calling or Proceeding | Matching final | Disarm E/F before callbacks. Response callback, then Completed event with final status. K uses T4 on UDP and zero on reliable transport. |
| Client Calling or Proceeding | E | Send exact saved bytes on UDP. Double interval up to T2 in Calling. Use T2 in Proceeding. On next due E after an exhausted limit, retire with local 408. |
| Client Calling or Proceeding | F | Retire with local 408 and timer notification. Produce no SIP timeout response or ACK. |
| Client Completed | Matching response or K | Absorb responses without notifications. K retires with final status. |
| Server Trying | Matching request | Absorb the duplicate. |
| Server Trying or Proceeding | Eligible transmitted 100 | Enter or remain Proceeding, replace UDP replay bytes and send a transmit event. |
| Server Trying or Proceeding | First transmitted final | Enter Completed with final status. Replace UDP replay bytes. Set J to TD on UDP and zero on reliable transport. |
| Server Proceeding | Matching request | Replay latest provisional on the original reliable flow or UDP route. Suppress request delivery. |
| Server Completed | Matching request | Replay latest final on UDP. Preserve the completion deadline and suppress request delivery. |
| Server Completed | J | Retire with final status. |
| Active server | Response transport failure | Report the cause to the owner and retain the current phase, replay and applicable deadline. |

When F and E are both due, process F first. Reliable completion can retire immediately after Completed notification and requires no positive wait. Every normal retirement notifies Terminated then Destroyed. An explicit local or timer timeout status belongs to metadata. Never encode a synthetic 408 or ACK.

Only status 100 is permitted as a provisional. Compute the nominal first reset to T2 by summing elapsed retry intervals through the first interval whose successor is T2. On UDP no 100 may go out before that threshold. On any transport, if a response is still absent at the threshold, send a prepared 100. Cancellation of an early queued 100 leaves the automatic response available. Wire 408 is refused at submission. Revalidate outgoing status and transaction identity following pre-encoding hooks.

## Risks / Trade-offs

- A live server holds only what it needs for response routing and its prepared automatic Trying response. The whole ingress frame need not be retained.
- Replay storage is charged by actual counted bytes and can be exhausted independently of the active transaction count.
- Timer progress depends on the existing endpoint scheduler. The protocol deadlines retain their original semantics when a callback or writer runs late.
