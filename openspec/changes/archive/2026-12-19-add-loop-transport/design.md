## Context

The [SIP transport handoff](../../../../handoff/openspec/specs/sip-transports/spec.md) defines network type queries and the observable datagram loop. Changes 23 and 24 provide endpoint services, prepared send references and read-only parsing. Change 26 adds general ingress and transmit hooks.

## Goals / Non-Goals

- Implement transport metadata and an endpoint-owned datagram loop.
- Submit a prepared message through one selected transport and preserve the timing and ownership differences between rejection, inline completion and pending completion.
- Reflect counted SIP data with independent delivery and completion controls. Defer network selection, packet sockets and the general module pipeline.

## Decisions

### Type and startup

`TransportType` names unspecified, UDP/TCP/TLS IPv4 and IPv6, loop and loop-datagram. `TransportType.Info() TransportInfo` reports protocol, address family, properties and default port. UDP is a datagram type, TCP is reliable, and TLS is both reliable and secure. `LookupTransportType(string) TransportType` maps ASCII case variants of UDP, TCP and TLS to IPv4 defaults and returns unspecified for all other names. IPv6 variants have the same protocol name and distinct family. Local types have no network port. Keep one public address family representation.

`Endpoint.StartLoopTransport(receive func(*ReceiveContext)) (*Transport, error)` registers a datagram loop and returns its endpoint-owned borrowed handle. `Transport.Info()` has the same metadata as its type. `Retain()` returns an independently releasable transport handle while registered. `Shutdown()` withdraws registration and drops its reference, while retained handles and accepted operations keep the loop live until their own references retire. A live endpoint permits work using a retained handle after graceful withdrawal. Endpoint closure force-retires transport work and leaves retained metadata readable until `Release()`. Use the existing shared reference diagnostics where applicable. Limit live registrations including withdrawn transports still held.

### Send and reflection

`Transport.Send(ctx context.Context, out *SendContext, destination netip.AddrPort, done func(*SendContext, TransportSendResult)) (TransportSendResult, bool, error)` accepts a live prepared reference and an explicit selected transport. The zero `netip.AddrPort` denotes local delivery. An address supplied to a local transport is rejected. The result holds a nonnegative `Count` and an `Err`. The final error distinguishes submission rejection and leaves the caller's reference unchanged. Transfer the submitted reference on acceptance before dispatch and preserve independent `Retain()` obligations. Reuse `resourceRef.transfer` for the diagnostic owner. An inline success returns the counted result and invokes no send completion. Pending returns an empty result and later invokes one supplied completion with a borrowed send handle. Represent the caller token through the callback closure. A zero-delay simulated failure rejects before reference transfer. A delayed simulated failure is an admitted completion failure.

Freeze the exact counted encoded extent before acceptance. Charge the worst-case encoding allocation to the endpoint's transport byte budget before allocating, and keep it charged through the last applicable event. A body with unavailable size gets one bounded write within reserved endpoint workspace. Preserve all other sizing errors. Use existing SIP writing and read-only parsing, including parser registry snapshots. An explicit send requires a wire-ready message. Requests require a valid Via, including the compact form. Callers must replace the blank Via from request preparation before submission. Encoding rejection preserves the prepared request and caller ownership. Reflect the same wire octets and same transport metadata via the start callback. A local receive has no network peer. `ReceiveContext.Peer` and `SendContext.Destination` expose that absence. Their transport methods borrow the canonical startup handle for the selected loop, even when the caller supplied a separate retained handle. `SendContext.EncodedBytes` borrows the frozen prefix during completion. Retained send handles still require serialized access. Clear delivery-only state when the outstanding send completion ends.

### Timing and retirement

Use `time.Duration` controls with independent `SetLoopReceiveDelay`, `SetLoopCompletionDelay` and `SetLoopDelays`, and `SetLoopDiscard` and `SetLoopFailure`. Return previous values for individual setters and use an error for an invalid or retired handle. Snapshot settings per operation. Zero receive delay reflects inline. Zero completion delay returns inline. Positive delays use the endpoint-owned scheduler. A discard succeeds without ingress. A delayed failure has no ingress.

Each transport admission uses registration, operation and encoding limits in `EndpointLimits` (`TransportRegistrations`, `TransportOperations`, `TransportBytes`). Reserve before expensive work and roll back all unsuccessful admissions, including late encoding, validation or timer-capacity errors. Use a single acceptance boundary for reference transfer and all delayed events. Delayed callbacks that raced a provisional admission observe its commit decision before invoking application code. If two timers are needed and either fails to reserve, cancel any admitted half and reject cleanly. Reject an already canceled context. During a pending send, claim either completion or cancellation once. Use a bounded waiter for the caller's cancellation signal and stop it at the local send result. This leaves custom context stop callbacks off the timer worker and endpoint shutdown paths. Late cancellation cannot revoke a successful delayed reflection. A nil completion still retires all accepted work. Inline reflection begins before a delayed completion is delivered. Equal positive delays do not order callbacks on different workers. Do not execute user code under a registry, reservation or scheduling lock. Endpoint closure stops admission, cancels and drains accepted local work and callbacks, and then tears down timers and modules.

## Risks / Trade-offs

- A callback from accepted zero-delay work can run before submission returns. The caller must retain a separate send handle to keep access after transfer.
- Canceling pending receive work cannot retract an inline result or already delivered message.
- The loop receive callback is the local ingress boundary. Full receive module ordering, held frames and network peer metadata are implemented in 26.
