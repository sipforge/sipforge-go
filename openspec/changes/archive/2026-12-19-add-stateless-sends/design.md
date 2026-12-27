# Design

## Context

Implement [SIP endpoint requirements 30–40](../../../handoff/openspec/specs/sip-endpoint/spec.md#L351) with the [Go admission and ownership rule](../../../docs/architecture.md#admission-and-lookup). Use [RFC 3261 §8.1.1.7 and §18](https://www.rfc-editor.org/rfc/rfc3261.html#section-18), [RFC 3581 §4](https://www.rfc-editor.org/rfc/rfc3581.html#section-4) and [RFC 5630 §5.1.1](https://www.rfc-editor.org/rfc/rfc5630.html#section-5.1.1). Reuse changes 24–31 for transport admission, message encoding, reversible route preparation and location.

## Goals / Non-Goals

- Complete the verified IPv4 unicast UDP and TCP profiles and reuse the supported IPv6 and authenticated TLS transports.
- Keep raw submission below SIP encoding and application message hooks.
- Leave transaction, discovery and retransmission machinery to their owning changes.

## Decisions

### Public submission contracts

`StatelessOptions` carries optional `Transport *Transport`, `TLSClientPolicy *TLSClientPolicy`, `EnableHiddenRoutes bool` and `DisableRPort bool`. `StatelessResult` embeds `TransportSendResult` and adds `Candidate LocationCandidate` and `CanContinue bool`. `StatelessCompletion` is `func(*SendContext, StatelessResult) bool`. The boolean permits another candidate only when `CanContinue` is set. The callback borrows the same prepared message in its send scope. Capture caller correlation in the closure.

- `Endpoint.SendRequest(ctx context.Context, out *SendContext, options StatelessOptions, complete StatelessCompletion) (TransportSendResult, bool, error)` prepares and submits a request.
- `ResponseSendOptions` embeds `StatelessOptions` and has `Route *ResponseRoute`. `Endpoint.SendResponse(ctx context.Context, out *SendContext, in *ReceiveContext, options ResponseSendOptions, complete StatelessCompletion) (TransportSendResult, bool, error)` accepts a supplied snapshot from the same live receive scope or computes it. Recheck a supplied immediate route in that scope. `Endpoint.Respond(ctx context.Context, in *ReceiveContext, code int, reason string, extra []sip.Header, body *sip.Body, options ResponseSendOptions, complete StatelessCompletion) (TransportSendResult, bool, error)` combines construction and submission.
- `RawSendOptions` carries optional `Transport *Transport`, `Type TransportType` and `TLSClientPolicy *TLSClientPolicy`. `Endpoint.SendRaw(ctx context.Context, data []byte, peer netip.AddrPort, options RawSendOptions, complete func(TransportSendResult)) (TransportSendResult, bool, error)` uses an explicit peer. `Endpoint.SendRawURI(ctx context.Context, data []byte, uri *sip.URI, options RawSendOptions, complete func(TransportSendResult)) (TransportSendResult, bool, error)` uses location. An unspecified explicit raw type uses UDP and the peer's family unless a compatible transport is supplied.

A nonnil submission error leaves a prepared message with the caller and means no completion. A nil submission error transfers one reference even if an accepted operation fails inline. The second return value reports pending local completion. Inline structured and raw URI completion report the result through their callbacks and the inline result. Explicit raw completion is called only for pending work. A structured callback may use its message during the callback or retain an independent reference. Once accepted, edit a retained sibling only after the operation is terminal. Call endpoint Close outside send callbacks.

### Shared admission and transport selection

Bound flow admission with `EndpointLimits.StatelessOperations` defaulting to 128. Continue to count a flow through its completion callback. Reserve raw payload bytes from the shared transport byte budget before copying, and let the existing transport lanes own I/O holds and application encoding storage. Resolve a target after the flow owns the submitted reference. An error from the location path after this boundary is an accepted flow outcome, including closure and capacity. Location and pending transport completion drive the flow without polling. A bounded observer forwards caller cancellation to an endpoint-owned context. Also check the captured caller signal before candidate continuation and socket admission so an inline attempt cannot outrun cancellation propagation. Endpoint close stops admission, retires locations and transport sends, and joins admitted stateless work before module teardown.

Use an explicitly selected endpoint-owned handle only for compatible candidate type, family and peer. Hold that transport through deferred work under endpoint protection. Automatic UDP selection acquires an active registered transport of the correct family in registration order. For TCP and TLS use the existing outgoing acquisition. Automatic TLS acquisition without a supplied client policy derives a strict policy from the original route reference host. Use that identity independently of an `maddr` or returned service target. An explicitly selected outgoing TLS flow carries its existing authenticated policy. The caller chooses a handle with the expected identity, and any supplied policy must match it. Use only a secure transport for SIPS. A withdrawn or replaced socket must never be treated as the original immediate response flow.

### Request attempt

Inspect the request and perform reversible route preparation before transferring ownership. The verified stateless request and raw URI profile uses unicast routing. Reject a URI with TTL before admission and reject a resolved multicast candidate for a structured request. In the UAC wire step normalize SIP entries to SIPS if the original Request-URI requires an all-SIPS route set. Preserve the Route order and field parameters. A strict secure next hop becomes a SIPS Request-URI. After the pre-encoding hooks, validate a supplied Contact against the actual Request-URI and first emitted Route. Reject non-SIPS Contact with either SIPS condition, non-SIP Route values in the all-SIPS projection, and a serialized `transport=tls` URI parameter. Route selection still uses the computed original hop. SIP URI utility parsing remains independent of wire preparation.

Use the transport's published sent-by and actual protocol, a unique generated Via branch for each generated candidate attempt, and bare rport for default UDP. Preserve lower Via rows. For unknown path MTU, a structured UDP request exceeding 1,300 encoded bytes must use a reliable candidate. Rebuild the top Via for a same-peer TCP promotion when automatic selection permits it. An explicit selection that cannot satisfy the limit reports an unsuitable attempt. Measure the exact post-hook bytes for replayable entities. With an application entity that cannot be replayed, choose the reliable candidate before the writer when the available workspace bound cannot prove a UDP fit. Once such a writer starts, a later failure cannot authorize re-encoding it. A failed candidate otherwise reports whether another candidate is available. Advance only on callback permission, with the original submitted message owned until terminal completion. Preserve a callback's correlation and a separately retained input handle.

### Response attempt

Use the same-flow response scope when a route has an immediate peer. The receiving socket generation guard remains in effect at send admission. A host route uses the selected host, Via port and transport profile through location. Preserve the prepared Via order and annotations. Build a combined response using the existing endpoint response constructor, append independently owned extra fields and body, and release the implicit reference on rejection.

The immediate symmetric UDP profile uses a concrete bound source address and port. A wildcard binding cannot guarantee the original local IP with the portable receive metadata, so decline immediate symmetric submission in that case. The verified response profile uses unicast peers and concrete binds.

### Raw attempts

Reserve and copy the exact raw extent before accepted URI work can defer. Keep an owned extent through pending TCP/TLS queue access and release its budget at terminal completion. Reuse UDP reservation, the TCP/TLS serialized write lane and the socket deadline and cancellation contracts. The raw path invokes no structured transmit hooks. A non-SIP raw destination returns missing route set. Location failure after acceptance suppresses transmission and completes the request once. Raw URI sending uses the first usable resolved route and reports its one outcome.

## Risks / Trade-offs

- Module hooks can edit the request before encoding. Recheck the secure hop requirement and size using the actual encoded attempt.
- The default built-in location profile is address-only. DNS search and SIP SRV selection follow change 77.
- UDP symmetric replies with an unspecified bind require original-destination metadata to select a local source address. The concrete-bind profile guarantees the original address while supporting all existing portable backends.
