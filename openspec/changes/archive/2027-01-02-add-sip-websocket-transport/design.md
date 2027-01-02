# Design

## Context

The maintainer selected dedicated WS and WSS listeners, outbound connections by URL and by SIP routing, strict rejection of the SIP URI parameter `transport=wss`, and `github.com/coder/websocket v1.8.17` with Go 1.26. The API and integration details below are proposed for review. See the [proposal](proposal.md) and deltas for [transport](specs/sip-transports/spec.md), [routing](specs/sip-routing/spec.md) and [endpoint](specs/sip-endpoint/spec.md) behavior.

The [roadmap](../../../../docs/roadmap.md) already covers listeners, location, delivery and service ownership in changes 28–32 and 94–103. RFC 7118 is new scope. Track it separately from the archived [coverage](../../../../docs/coverage.md) rows. The following handoff requirements constrain integration.

| Baseline and requirement names | Application to WebSocket |
| --- | --- |
| [sip-transports](../../../../handoff/openspec/specs/sip-transports/spec.md) 1–2, 5–6, 26–49, including network metadata, SIP stream boundaries and explicit sends | Extend metadata and retain send ownership and TLS verification. The Content-Length stream rule applies to TCP and TLS. RFC 7118 defines the new message boundary. |
| [sip-routing](../../../../handoff/openspec/specs/sip-routing/spec.md) 1–5, 13–28, 29–36, including SIPS security preference, attached transports, SRV service selection and response destinations | Specialize the TLS preference to WSS when the hop selects WebSocket. Preserve the secure requirement and the existing DNS profile. Restrict replies to the receiving connection. |
| [sip-endpoint](../../../../handoff/openspec/specs/sip-endpoint/spec.md) 7, 13–19, 30–40, including dispatch and counted raw transmission | Use the same holds, hooks, completion and shutdown contracts. Limit raw WebSocket output to a single SIP message. |

## Goals / Non-Goals

Give a SIP client an independent outgoing connection and let either role send requests and responses after upgrade. Keep frame storage, callbacks, deadlines and registration under the existing endpoint limits. Follow [ADR 0001](../../../../docs/adr/0001-shared-buffers.md), [ADR 0002](../../../../docs/adr/0002-poll-and-lifetime.md), [ADR 0003](../../../../docs/adr/0003-structured-logging.md) and [ADR 0005](../../../../docs/adr/0005-endpoint-services.md).

The WebSocket layer owns HTTP/1.1 Upgrade and WebSocket control traffic. HTTP/2 extended CONNECT, compression, an embedded application HTTP handler, periodic keep-alive scheduling, proxy discovery, NAPTR and automatic registration recovery are outside this change. Application code decides account authorization and which browser connection to retain for future requests.

## Decisions

### Public API and ownership

Expose these proposed methods on `endpoint.Endpoint`, also available through the root alias. The signatures are illustrative.

```go
StartWS(local netip.AddrPort, options WSListenerOptions) (*transport.WebSocketListener, error)
StartWSS(local netip.AddrPort, options WSSListenerOptions) (*transport.WebSocketListener, error)
AcquireWebSocket(ctx context.Context, rawURL string, options WebSocketAcquireOptions) (*Transport, error)
AcquireWebSocketCandidate(ctx context.Context, target RouteTarget, candidate LocationCandidate, policy *TLSClientPolicy) (*Transport, error)
```

- `WSListenerOptions` carries a path, publication, timeouts, framing limits, allowed origins, an optional upgrade authorization callback, state callback and failed-accept callback. `WSSListenerOptions` embeds those settings and requires `TLSServerOptions`. Bind each listener to its own port. Report `LocalAddr` and `PublishedAddr` separately. `Close` stops acceptance and pending upgrades. Established transports live independently.
- `WebSocketAcquireOptions` supplies an optional immutable TLS client policy, an optional Origin, cookies and HTTP authorization, publication and `DisableReuse`. A single method uses the URL scheme to select WS or WSS. Reject TLS-only settings on plain WS. Acquisition waits for an established connection under the caller deadline and returns an owned handle requiring `Release`. Canceling that context after success leaves the connection usable.
- `AcquireWebSocketCandidate` consumes the routing result of `Locate` or `LocateSequence` by value, validating protocol, security, family and concrete address. It uses automatic client settings and returns an owned connected handle with the same cancellation contract. This entry point lets `invite` and `event` dial a selected SRV or provider address exactly once while retaining the original authority. Both public acquisitions share the bounded establishment operation. Routed sends schedule it outside the location callback, transaction lane and shared locks, then return the result to the owning operation. Cancel or release a late result if the owner retired.
- Add an optional `Config.WebSocket` value for automatic client path, establishment and message deadlines, framing limits and client publication. Defaults use `/`, existing stream timing and framing defaults, and system trust. Keep credentials scoped to explicit acquisitions. For automatic WSS use the request's TLS policy when supplied. No server certificate or listening socket is needed for either client path.
- Append `WS`, `WS6`, `WSS`, `WSS6` to `transport.Type` to preserve existing values. Follow the established alias pattern in `endpoint` and the root. Reuse `Transport`, `StreamInfo`, `TLSInfo` for WSS, state notifications, `Retain`, `Release` and withdrawal. On outgoing connections use explicit client publication or the actual local socket for Via. On accepted connections use the listener publication.
- A dedicated listener avoids the lifetime ambiguity of externally owned HTTP servers. Waiting for explicit acquisition gives callers a usable connection or an inspectable handshake error. A routed send instead transfers ownership at normal admission and reports later establishment failures through the existing completion or transaction event.

### Transport integration and handshake

Use the [pinned WebSocket module](https://pkg.go.dev/github.com/coder/websocket@v1.8.17) behind the transport boundary. Its [ISC license](https://github.com/coder/websocket/blob/v1.8.17/LICENSE.txt) requires the copyright and permission notice in copies. Its [module manifest](https://github.com/coder/websocket/blob/v1.8.17/go.mod) declares Go 1.26 and no additional module requirements. The [handshake allocation fix](https://github.com/coder/websocket/security/advisories/GHSA-33vc-2298-wqj8) rules out earlier Go 1.25-compatible releases. A second RFC 6455 codec would duplicate masking, fragmentation and control handling.

Keep HTTP and WebSocket I/O in `transport` and private socket helpers. The endpoint owns admission, state publication, dispatch and holds. Use a message reader and writer alongside the existing stream lifecycle and ordered send queue. Adapting WebSocket to a byte stream would discard message boundaries and impose the TCP length rule.

1. Reserve connection and handshake capacity before starting work. Use an endpoint-owned HTTP/1.1 server with bounded accepts, read-header and upgrade deadlines, maximum header bytes and a private error sink. Reject wrong paths, HTTP bodies, invalid upgrades and disallowed origins before switching. Match the escaped path exactly, including the leading slash. Query data belongs to authorization. Allow an absent Origin for native clients and otherwise require the corresponding HTTP(S) origin or an explicitly allowed origin. Compare scheme, host and effective port. Reject malformed, duplicate and null origins.
2. Run the server authorization hook with the attempt context and a bounded snapshot of peer, resource, Origin, cookies and authorization outside shared locks. Use the ADR 0002 verification pattern. Cancel the wait on timeout or close, ignore a late reply and charge the worker until return. Callbacks must return before waiting on listener or endpoint close. Permit acceptance, 403 or 401 with validated challenge fields. A typed client upgrade error carries status and bounded challenges for explicit retry. Keep HTTP credentials out of SIP headers and automatic cross-service reuse. [RFC 7118 §7](https://www.rfc-editor.org/rfc/rfc7118.html#section-7)
3. For each endpoint serialize outgoing establishment by normalized socket IP and port, including different names and resources. Bound waiters, honor cancellation separately and recheck reuse after the preceding attempt completes. Release the slot on all exits. Use an endpoint-owned HTTP client with redirects and environment proxies disabled and a dial function pinned to the selected peer. Bound response headers and the entire establishment interval. [RFC 6455 §4.1](https://www.rfc-editor.org/rfc/rfc6455.html#section-4.1)
4. Reuse the private TLS policy and verification machinery before HTTP Upgrade. Require DNS SNI and certificate matching for the WebSocket authority, including when DNS routes to another host. Use IP SAN checks without SNI for literals. Reject a conflicting name, honor client-certificate requirements and verification vetoes, and publish detached TLS diagnostics independently of HTTP success. [RFC 7118 §9](https://www.rfc-editor.org/rfc/rfc7118.html#section-9) and [RFC 6066 §3](https://www.rfc-editor.org/rfc/rfc6066.html#section-3)
5. Offer only `sip`. Check the client's complete protocol token list for the exact token before calling Accept. Pass a validated offer containing only that token to avoid case-folded selection. Verify a single exact selection on the 101 response before publishing. The dependency permits an empty selection and compares tokens case-insensitively. A rejected handshake never emits Connected. [RFC 7118 §4](https://www.rfc-editor.org/rfc/rfc7118.html#section-4), [server selection](https://github.com/coder/websocket/blob/v1.8.17/accept.go#L243) and [client validation](https://github.com/coder/websocket/blob/v1.8.17/dial.go#L281)

### Routing and connection identity

| Input | Network selection | Top Via |
| --- | --- | --- |
| `sip:edge.example;transport=ws` | WS, default port 80 | WS |
| `sips:edge.example;transport=ws` or secure route via WebSocket | WSS, default port 443 | WSS |
| `sip:alice@example.org` sent over a selected `wss://edge.example:8443/ws` | Existing connection to edge.example, resource `/ws` | WSS |
| Selected next hop with `transport=wss` | Reject with `ErrInvalidRoute` before lookup | No send |

Parse the SIP transport parameter separately from Via lookup. Keep opaque URI parsing lossless. The maintainer chose strict rejection at route selection for the unsupported spelling. A secure requirement upgrades a WS preference to WSS during selection and location, including strict route preparation. Enforce it again at admission with automatic preference disabled. The existing generic TLS override in `routing/request.go` and `routing/location.go` would lose WebSocket framing. [RFC 7118 §§5.1–5.2](https://www.rfc-editor.org/rfc/rfc7118.html#section-5.1)

Preserve the selected URI's explicit transport constraint separately from its effective preference. Both a bare SIPS URI and one specifying TCP currently produce TLS metadata. Check the original parameter before applying a WebSocket selection, including in raw URI routing. Keep the constraint with the private saved hop in `routing.RequestPreparation` for repeated strict preparation. A TLS preference inferred from SIPS allows WSS, while explicit TCP or TLS excludes WebSocket. Keep the public `routing.Target` shape stable.

For automatic selection preserve provider precedence, address families, explicit ports and SRV fallback. Use `_sip._ws` and `_sips._ws` for configured discovery, combining the service labels with the registered WS protocol. Keep the project's single-service profile without NAPTR. Use the original reference host and effective service port for the WebSocket authority. A resolved address controls the socket only. Construct the resource from the configured path. [RFC 3263 §4.2](https://www.rfc-editor.org/rfc/rfc3263.html#section-4.2), [IANA mappings](https://www.iana.org/assignments/sip-table) and [routing requirement 19](../../../../handoff/openspec/specs/sip-routing/spec.md#L245)

Resolve explicit URL hosts using the endpoint's location machinery with the effective URL port already set. Preserve the original Host, escaped path and raw query. Reject incompatible provider protocols. Reuse connected outbound handles only within one endpoint, keyed by protocol and family, peer, authority, resource, Origin, publication and immutable TLS policy identity. Use stable default policy identity per authority. Disable automatic reuse for acquisitions with cookies or authorization. Callers can explicitly retain and select such a handle. Keep resource and credential data out of diagnostics.

An explicit WebSocket selection pins the network peer independently of the SIP URI, including a retained inbound connection for a browser Contact. Preserve SIP route validation and edits. Skip a second SIP host lookup and use the actual peer for delivery. Enforce endpoint ownership, liveness, SIPS, any explicit transport restriction and policy compatibility before mutation. Ordinary TLS selection and authenticated WSS acquisition need separate branches. A browser connection retained for an explicit send is ineligible for automatic outgoing acquisition.

Capture the receiving endpoint and unique connection generation in prepared WebSocket responses, without acquiring a transport hold. Preserve that identity through copies, transaction replay and delayed sends. Check it at direct and routed submission, even when two live connections share the same socket address. Reject a missing or substituted connection. Block host fallback after disconnect. Raw response bytes have no receive context. The caller must supply the original handle in `RawSendOptions.Transport` and is responsible for that association. Check endpoint, peer and liveness and prohibit automatic acquisition for these replies. Keep current request-side Via annotation and accept responses without `received`. [RFC 7118 §5.3](https://www.rfc-editor.org/rfc/rfc7118.html#section-5.3)

### Delivery and shutdown

Use one continuous reader and serialized data writes per connection. Apply the aggregate read limit before reading, reserve backing capacity before growth and bound assembly time independently of idle time. Validate completed text as UTF-8. Reuse `sip.DatagramMessageLength` only with an added exact-extent check. With no declared length, all remaining octets are body data. Avoid scanning binary bodies for a second start line. Drop malformed SIP messages as a unit. Retire on WebSocket framing errors, invalid text or excess size. [RFC 7118 §§4–6](https://www.rfc-editor.org/rfc/rfc7118.html#section-4.2)

The reader must keep handling Ping and Close while a SIP hook runs. Transfer each complete immutable message and its receive metadata to a per-connection FIFO charged against `StreamReadBytes` and `TransportOperations`. A single dispatch owner per connection uses the existing SIP parser, frame leases and hooks in order. Never wait for hook completion on the reader. On overflow retire the connection, discard unclaimed work and release reservations. Finish claimed callbacks under their existing holds. Reserve separate control and retirement capacity. Verify with a blocked receive hook and an independent peer.

Verify masking in both directions with independent local peers. The [v1.8.17 read loop](https://github.com/coder/websocket/blob/v1.8.17/read.go#L175-L205) rejects unmasked client frames but lacks the reciprocal masked-server check required by [RFC 6455 §5.1](https://www.rfc-editor.org/rfc/rfc6455.html#section-5.1). On a successful outbound Upgrade, wrap the HTTP transport's 101 response body before the dependency consumes it. Preserve its read, write and close contract. Check the mask bit of every incoming frame, track only header progress and payload length across reads and terminate on a masked server frame before passing it on. This works on plaintext after TLS, including bytes buffered with HTTP 101. Test split headers, extended lengths, interleaved controls and several frames per read without buffering payloads twice.

Check complete outgoing bytes for UTF-8 after hooks and serialization. For raw sends validate one SIP envelope and extent before writing, preserving every octet. Require an explicit receiving connection for raw WebSocket replies. Keep local send counts in SIP octets. A successful write counts the entire payload. A failed message write reports zero confirmed SIP bytes and a terminal error. Allow callback-approved stateless continuation to a compatible candidate after a failed automatic upgrade. Suppress replay on a pinned connection or after a write has started because peer delivery can be uncertain.

Use the endpoint's ordinary admission and ordered completions, including cancellation before a queued write starts. An in-flight library I/O cancellation can close the connection. Retire the flow once, fail dependent work and prevent late publication. Keep the read loop independent of individual send and upgrade contexts. Close the underlying owned socket to interrupt a stalled close handshake. Track upgraded sockets explicitly since [HTTP shutdown](https://pkg.go.dev/net/http#Server.Shutdown) excludes hijacked connections.

Apply the same selection logic to stateless and stateful requests, registration retries and refresh, INVITE dialog routing and subscription delivery. In particular, `invite/session_routing.go` and `event/subscriber_send.go` select transports separately. Retain the selected connection for the associated exchange, release on replacement or retirement, and fail a lost pin. A changed route must pass the same suitability checks. Preserve reliable transaction behavior, including transaction ACK on the original connection for a failed INVITE, Timer H without G and the distinct INVITE success handling.

## Risks / Trade-offs

- A permissive handshake can admit another protocol. Mitigate with independent HTTP peers that exercise missing, repeated and wrong-case selections on both sides.
- Multiple tenants can share a socket address. Test credential isolation, authority, path, query and TLS identity independently of handshake serialization.
- A blocked handshake, application callback or writer can consume scarce capacity. Bound all phases, run callbacks outside locks, count pending work until release and race shutdown with barriers.
- Adding a field to `Config` affects unkeyed literals. Document migration to keyed fields and compile external examples with both client modes.

## Migration Plan

Move the root, adapters and workspace to `go 1.26.0` together. Update the shared lint target and the CI test matrix to 1.26.x and 1.27.x. Replace the current v2.5.0 lint pin with a tested Go-compatible release, proposed [v2.13.2](https://golangci-lint.run/docs/product/changelog/#v2132). Verify dependency graphs, notices and adapter isolation. Document the new minimum for development and future versions while retaining accurate installation guidance for the published candidate.

Consumers can keep their existing transport configuration and migrate any secure WebSocket SIP URI to `sips:…;transport=ws`. An explicit WSS URL can carry a regular SIP target. To roll back before publication, revert this change as a unit including manifests and CI. A published correction requires a new version under the [release policy](../../../../docs/releasing.md).
