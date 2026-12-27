## Context

The [SIP transport handoff](../../../../handoff/openspec/specs/sip-transports/spec.md) defines UDP startup, attachment, publication, datagrams and held transport lifetime. The [endpoint handoff](../../../../handoff/openspec/specs/sip-endpoint/spec.md#L160) defines receive module ordering, manual dispatch and structured transmit phases. Change 25 supplies explicit admission, transport registrations and loop reflection. Follow [ADR 0001](../../../../docs/adr/0001-shared-buffers.md) for borrowed, held and copied ingress.

## Goals / Non-Goals

- Start and attach bounded UDP transports, deliver complete SIP datagrams and send to explicit typed peers.
- Share inbound module dispatch across UDP and the local loop. Preserve the loop's explicit receive observer.
- Provide bounded independent frame holds and copied receive contexts, and pre-encoding and post-encoding hooks around explicit UDP sends.
- Leave UDP pause and restart, stream transport integration, routing, and automatic protocol responses to their owning changes.

## Decisions

### UDP owner and lifecycle

`Endpoint.StartUDP(local netip.AddrPort, options UDPOptions) (*Transport, error)` and `Endpoint.AttachUDP(conn *net.UDPConn, options UDPOptions) (*Transport, error)` return the endpoint-owned startup borrow. `UDPOptions` carries optional `Published PublishedAddress`, `ReadOperations int` with default one, `MaxDatagramBytes int` with the conventional UDP payload maximum as the ingress default, and an optional `Family AddressFamily` to validate the actual bind. `PublishedAddress` carries a host and numeric port. `Transport.LocalAddr()` reports the bound endpoint and `Transport.PublishedAddr()` reports publication separately. With an explicit bind and omitted publication use its numeric address and assigned port. Use the actual Go socket address and recognize IPv4-mapped addresses in the IPv4 profile. Require a bound, unconnected socket for attachment. Failure leaves an attached socket with its caller.

Reserve the socket registration, reader operations and charged read slabs atomically before accepting it. Use one owned buffer per outstanding UDP reader. Concurrent Go reads can complete independently. Mark and stop the socket through its registration on forced retirement. Do not expose native descriptors or impose a caller-managed queue. Route UDP sends through the socket's existing bounded write lane. Reserve that lane before transferring the prepared message, then return the admitted inline UDP result with its nonnegative local count and separate error. One call emits one datagram.

Provide `Transport.SetStateHandler(func(*Transport, TransportStateEvent)) error` for shutdown and destruction observations. Graceful shutdown withdraws startup and future acquisitions first, delivers its event outside endpoint locks, then drops the registration claim. Owned references and work in flight keep UDP and loop transports live. Last release closes the attached UDP socket and reports destruction after the socket has closed. Endpoint closure force-retires all sockets, drains reader and send work, then drains module traversals. State handlers can inspect metadata and cannot wait on endpoint closure from their callbacks.

### Datagram ingress and frame lifetime

Read datagrams independently into fixed size-classed slabs using the UDP reader budget. Drop truncation before framing. Select the declared SIP datagram extent through the existing SIP framing helper, parse with the frozen endpoint parser and an isolated scratch instance, and dispatch one message. Keep the actual datagram size, receive time, canonical transport and typed peer separate from the selected frame extent. A local loop has no network peer. Expose `ReceiveContext.DatagramSize()`, `ReceivedAt()` and `Peer()`. The typed peer already provides numeric address and source port.

Reuse an ingress slab and scratch while nobody retains them. A frame hold shares immutable parsed data and charged backing capacity. The first hold on a backing charges its complete capacity against the endpoint's `FrameRetentionBytes`, and every hold counts against `FrameHolds`. Shared lookup and release synchronize with callback retirement. On retention, switch the reader to a new slab while the old backing remains charged to the separate retention quota. The last detached release returns only bookkeeping and lets Go reclaim detached storage. Frame holds do not retain transports. Budget bookkeeping outlives endpoint services. `FrameRef.Message()` borrows the same read-only representation. `FrameRef.Release()` retires its own hold after all readers finish.

`ReceiveContext.Clone()` owns a deep copy of current parsed values and metadata and retains the original transport. Make an independently owned read-only SIP clone without rerunning custom parsers. Keep the existing editable `MessageView.Clone()` for callers who need edits. A clone starts without module-private values and can be dispatched through its original live endpoint until release. `ReceiveContext.Release()` releases an owned clone. An ordinary receive callback borrows its context and needs no release. Use `SetModuleData(id ModuleID, value any) error` and `ModuleData(id ModuleID) (any, bool)` for bounded, lazily allocated per-context module values.

### Module dispatch and explicit send phases

Add optional `ReceiveRequest` and `ReceiveResponse` hooks to `Module`, each `func(*ReceiveContext) bool`. Use the existing pinned published snapshot and ascending dispatch order. Skip missing direction hooks and stop on handled. `Endpoint.DispatchReceive(in *ReceiveContext, options ReceiveDispatchOptions) (bool, error)` accepts zero-value traversal or an inclusive `Start ModuleID`, nonnegative `Offset int` counted over positions, and optional inclusive `MinPriority *int`. Reject an invalid origin or offset before calling hooks. Bare ingress remains silent even with capability tokens. The existing loop observer receives the reflected context in addition to normal module traversal.

Add `TransmitRequest`, `TransmitResponse`, `EncodedRequest` and `EncodedResponse` hooks to `Module`, each `func(*SendContext) error`. Each phase pins the same snapshot and visits applicable hooks in reverse receive order. Pre-encoding hooks can edit the prepared message. Post-encoding hooks inspect the frozen bytes. Both phases borrow the selected transport and destination. Treat a hook error as a submission veto and leave the caller with ownership, including any earlier pre-encoding edits. Do not deliver a completion or datagram on veto. Use exact counted bytes from the SIP writer, avoid stale output between attempts, and preserve the existing one-call bounded writer path. Keep lower-layer raw UDP I/O and application hooks out of shared registry locks.

## Risks / Trade-offs

- Multiple UDP readers allow independent concurrent dispatch. Ordering is defined within each module traversal, not between distinct received datagrams.
- A held small datagram charges its complete backing capacity. A clone owns just the independent message values and its transport reference.
- Endpoint closure must drain callback claims before modules are unloaded. Borrowed handles expire with their scope.
