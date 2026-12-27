# Go requirements for SipForge

**Maintainer-approved adaptations.** Apply these decisions alongside [automatic progress](coverage.md#automatic-progress) when deriving OpenSpec changes from the read-only [handoff](../handoff/README.md). These decisions supersede conflicting source clauses in the Go plan. They do not establish implementation or test evidence.

The mapping covers all 34 capabilities. Local requirement numbers link through the [coverage matrix](coverage.md) to source names, lines and change owners. The [architecture](architecture.md) defines the resulting contracts and the [standard library review](stdlib.md) covers implementation choices. Separate [compatibility and dependency decisions](architecture.md#decisions-for-review) remain open.

## Decisions before implementation

| First affected change | Decision | Effect |
| --- | --- | --- |
| 01–02 | Use exact byte slices throughout. | No mandatory trailing zeros or writable bytes beyond the input. Preserve limits, binary data and scratch reuse. |
| 03 | Give each endpoint its own services. | Use `NewEndpoint(cfg Config)` without a public runtime, host participation API or shared status registry. |
| 06–07, 15–17 | Keep platform mechanics internal to transports. | Use typed addresses, separate counts and errors, and preserve transport ownership. |
| 21, 36 | Express TLS and authentication capabilities through supported configuration and explicit policy. | Own negotiation deadlines internally. TLS server trust and reference identity are configurable and verified before establishment. |
| 23–24 | Protect borrowed access during retirement and unify prepared sends. | Acquire live handles atomically. Transfer one reference only on acceptance. |

## Buffers and scanners

### Read exactly the supplied span

[sip-uris](coverage.md#sip-uris) 1, 16, [sip-message-envelope](coverage.md#sip-message-envelope) 20, [sip-multipart](coverage.md#sip-multipart) 6, [xml-utilities](coverage.md#xml-utilities) 1, 7–9, [sip-presence](coverage.md#sip-presence) 28 and [sip-dialog-events](coverage.md#sip-dialog-events) 6 describe inputs or examples with a terminator, writable input, or an extra writable byte. Some only require accepting such input. They do not all forbid an exact-length slice.

Accept `src[:n:n]` even when it ends at the last byte of the allocation. Never reslice past its length or write into it. Pass a slice excluding any caller-owned sentinel. A following byte could be the first byte of another SIP frame. Requiring room there would defeat sharing or force a copy. Preserve the existing borrow and independent-copy contracts.

**Tests.** Parse the same entity from an exact allocation, a view followed by a nonzero guard and a view followed by a second frame. Check equivalent results, unchanged neighbors and no extra allocation on the scratch fast path. Include binary bodies with interior and final zero bytes. Repeat for multipart and XML inside a SIP body.

### Write only counted bytes

* **Terminated variants.** [text-utilities](coverage.md#text-utilities) 6–8, 15, [network-addresses](coverage.md#network-addresses) 19 and [runtime-lifecycle](coverage.md#runtime-lifecycle) 8 cover terminated variants or conditional interfaces. Omit those variants from the Go API, including the source's explicitly terminated helpers. Preserve bounded copies, ASCII comparison and explicit lengths.
* **Actual contract change.** [text-utilities](coverage.md#text-utilities) 14, [sip-uris](coverage.md#sip-uris) 21, 42, [sip-message-envelope](coverage.md#sip-message-envelope) 35 and [sip-multipart](coverage.md#sip-multipart) 31 specify terminated output. A successful Go writer returns `n` without appending a sentinel. The transmitted slice remains `dst[:n:n]`. This removes the mandatory store and spare byte. It does not change Content-Length.
* **Capacity.** Under [sip-message-envelope](coverage.md#sip-message-envelope) 38, keep `RequiredCapacity` as a sufficient bound including any required workspace. Size application writers without invoking them when a declared bound is available. If a body has no bound, retain the explicit size-unavailable result and single bounded write. Do not promise that exact wire length always suffices. Verify failure on a known short destination, unchanged guard bytes outside the supplied slice and byte-identical retransmissions. Where suffix preservation is required, also check unused space inside the slice.
* **Keep existing distinctions.** [xml-utilities](coverage.md#xml-utilities) 21–22, [sip-multipart](coverage.md#sip-multipart) 24–25 and [dns-messages](coverage.md#dns-messages) 3 already specify counted output. [integrity-utilities](coverage.md#integrity-utilities) 7–10 protects unused space, including on empty input. Do not apply a blanket rule that strips zeros from input or output.

### Keep useful parsing behavior

| Source | Go contract and verification |
| --- | --- |
| [text-utilities](coverage.md#text-utilities) 10–13, 24 and [sip-header-fields](coverage.md#sip-header-fields) 36–37 | Return a value, consumed extent and error where relevant. Omit an unchecked conversion that conflates invalid input and zero. Replace the internal scanner error callback with an error at the failing cursor. Keep prefix parsing, overflow direction, position, and the difference between fatal errors and recoverable rows. Omit the standalone callback and output argument. On invalid input the caller can leave its previous value unchanged. |
| [sip-uris](coverage.md#sip-uris) 17, [timer-scheduling](coverage.md#timer-scheduling) 17, [sip-registration](coverage.md#sip-registration) 6, [sip-event-subscriptions](coverage.md#sip-event-subscriptions) 9 and [sip-event-publication](coverage.md#sip-event-publication) 30 | Use explicit presence for optional values, such as a TTL plus a boolean. Keep omitted TTL distinct from zero. Keep absent expiry distinct from a request for removal. A missing deadline must be distinguishable from a due one. Preserve the URI profile's explicit port-zero behavior. |
| [sip-header-fields](coverage.md#sip-header-fields) 2, 22, 25, 28–31, 35–38 and [sip-endpoint](coverage.md#sip-endpoint) 21–22 | Freeze parser registrations per configured parser. Keep compact output local to the writer. Test two endpoints with different aliases. Preserve numeric limits, repeated rows, the 32-entry profile and atomic capacity failure. Avoid reserving 32 elements for every row. |

## Runtime and resource ownership

### Omit host-thread bookkeeping

[runtime-lifecycle](coverage.md#runtime-lifecycle) 1–6, 14 and 18–23 assume main-thread startup or registered workers in some cases. [LockOSThread](https://pkg.go.dev/runtime#LockOSThread) pins a goroutine to an OS thread. No reviewed SIP operation needs that affinity. Omit thread names, self-query, registration buffers and surrogate participant handles. Run concurrent release and cancellation tests with ordinary goroutines.

Replace the startup counter with one owner per service. A failed constructor must unwind partial work. Repeated close must have a defined result. Preserve synchronous final cleanup in reverse registration order, including repeated registrations, and fresh state after recreation. Preserve the distinct endpoint exit order in [sip-endpoint](coverage.md#sip-endpoint) 7, 10–12. Test that closing endpoint A leaves B live. Dropping balanced shared starts and host identity is a scope change. An endpoint using an explicitly supplied provider still leaves it with its caller.

[runtime-lifecycle](coverage.md#runtime-lifecycle) 7–10 requires component-specific status text to appear and disappear with initialization. Prefer typed errors with wrapped causes inspectable through [errors.Is and errors.As](https://pkg.go.dev/errors). Verify an error remains useful after shutdown. Omit registration of process-wide status ranges, startup-dependent error wording and native error number packing. Preserve local failure, protocol status and verification details separately.

### Narrow manual lifetime management

| Source | Go contract and verification |
| --- | --- |
| [sip-endpoint](coverage.md#sip-endpoint) 1–2, [sip-routing](coverage.md#sip-routing) 14, 36, [sip-header-fields](coverage.md#sip-header-fields) 24, 36, 41–42 and [sip-uris](coverage.md#sip-uris) 2, 24, 41 | Omit mandatory public allocation providers and generic releasable scopes. Use owned values, scoped borrows and optional caller scratch. Keep copied host and header data valid after source reuse. Preserve borrowed transport semantics. |
| [runtime-lifecycle](coverage.md#runtime-lifecycle) 11–15, [sip-non-invite-transactions](coverage.md#sip-non-invite-transactions) 7–8, 31, [sip-dialogs](coverage.md#sip-dialogs) 11, 23–24, [sip-invite-sessions](coverage.md#sip-invite-sessions) 19 and [sip-transfer](coverage.md#sip-transfer) 34 | Keep pooled frame holds, active transport leases and required guards explicit. Use independent snapshots for inspection without a live handle. Omit caller-supplied transaction lifetimes and public generic counters. Test final cleanup internally. Keep the finalization result observable on session release. A snapshot cannot replace an operation that needs a live object or exclusive access. |
| [sip-transports](coverage.md#sip-transports) 18–20, 38, 49, [sip-event-subscriptions](coverage.md#sip-event-subscriptions) 41, 43 and [sip-message-waiting](coverage.md#sip-message-waiting) 13 | Preserve delayed destruction, final transaction feedback and cancellation ordering. Test retirement while another goroutine still owns a reference. A Go pointer alone cannot keep a socket operational or prevent reuse of pooled bytes. |
| [dns-messages](coverage.md#dns-messages) 8–9, 20, [sip-presence](coverage.md#sip-presence) 28–29, 32, [sip-message-composition](coverage.md#sip-message-composition) 13–14 and [sip-session-recording](coverage.md#sip-session-recording) 28 | Keep independent decoded DNS and typed presence results. Raw XML, explicitly borrowed timestamps and transient recording metadata have shorter lifetimes. Overwrite source bytes in tests to distinguish independent results from borrowed ones. |

**Concurrency issue introduced by automatic progress.** A bare lookup returning an unretained pointer can race with retirement immediately after return. Restrict a borrow to an already protected callback or guard. Outside that scope acquire a live handle atomically with lookup, or return an independent snapshot. Race removal against lookup, verify no pooled state escapes, and reject new lookups after removal. Never call application code under a registry lock.

### Unify prepared send ownership

The [Go send rule](architecture.md#admission-and-lookup) is **acceptance transfers one reference, rejection leaves it with the caller**. Make admission explicit in the return contract. A submission error means rejection. Report later local failures through completion, including an inline completion after acceptance. Mark the transfer before an inline callback. An accepted operation that later fails still owns its reference. Queue admission counts as acceptance.

| Source | Source outcome | Go acceptance check |
| --- | --- | --- |
| [sip-endpoint](coverage.md#sip-endpoint) 31–32, [sip-non-invite-transactions](coverage.md#sip-non-invite-transactions) 27, [sip-event-subscriptions](coverage.md#sip-event-subscriptions) 10 | Successful submission transfers ownership. Direct rejection leaves ownership where specified. | Test inline success, deferred failure, immediate rejection and a separately retained sibling. |
| [sip-dialogs](coverage.md#sip-dialogs) 14 | Dialog send consumes even on failure. | Change pre-admission failure to leave the handle usable. |
| [sip-registration](coverage.md#sip-registration) 13 and [sip-event-publication](coverage.md#sip-event-publication) 22, 24 | Ordinary registration busy refusal and valid publication busy refusal consume a reference. | Change busy refusal to leave ownership with the caller. A queued publication still transfers it. |
| [sip-registration](coverage.md#sip-registration) 23–24, [sip-authentication](coverage.md#sip-authentication) 33–34 and [sip-invite-transactions](coverage.md#sip-invite-transactions) 26 | Reserved deregistration, single-use challenge tokens and derived requests have independent rules. | Preserve reserved send eligibility, consumption of a challenge token on attempted use, and independent unsent ACK and CANCEL messages. |

## Network boundaries

### Keep native details inside adapters

| Source | Go contract and verification |
| --- | --- |
| [network-io](coverage.md#network-io) 4, 13, 26, 29–30, [sip-routing](coverage.md#sip-routing) 16, 31 and [sip-transports](coverage.md#sip-transports) 6, 12 | Pass [netip.AddrPort](https://pkg.go.dev/net/netip#AddrPort) by value. Omit socket address byte lengths and address output buffers from the portable API. Keep packet length, family, source port, timestamp and observed peer. Verify IPv4, IPv6 and mapped peers separately. |
| [network-addresses](coverage.md#network-addresses) 2, 16, 20–25, 28, 35–36 | Keep network byte order where binary bytes are exposed. Preserve zones and any required flow data separately. Use family selection for IPv4 lookup. Treat disabled IPv6 parsing as an explicit compatibility profile. Keep parsing policy separate from resolver capability. |
| [network-io](coverage.md#network-io) 1–2, 5, 8–12, 16–20 and [sip-transports](coverage.md#sip-transports) 7–8, 13–16 | Prefer Go socket creation, binding and cancellation. Omit standalone unbound handles, would-block probes, numeric option levels, manual completion injection and select/kqueue timing from the portable API. Simulate completions in tests only. Preserve socket ownership on attach, port-zero binding, pause/restart and truncation handling. A timeout does not establish a would-block result. Never dispatch a truncated datagram as a complete SIP message. |
| [network-io](coverage.md#network-io) 15–16, 25, 30–31, 35, [secure-sockets](coverage.md#secure-sockets) 23–24, [sip-transports](coverage.md#sip-transports) 6, 25, 33, 47 and [sip-endpoint](coverage.md#sip-endpoint) 33–34, 40 | Replace negated statuses with nonnegative counts and errors. Process returned bytes before EOF as allowed by [io.Reader](https://pkg.go.dev/io#Reader). A partial stream send followed by an error is a failed whole send. Keep identity, cancellation timing, the right to continue to another candidate and exactly one terminal result. |
| [secure-sockets](coverage.md#secure-sockets) 1–4, 11–18 and [sip-transports](coverage.md#sip-transports) 41, 46 | Own handshake deadlines internally. Omit a caller-serviced scheduler and queue. Check requested settings against [tls.Config](https://pkg.go.dev/crypto/tls#Config). TLS 1.3 suite selection and suite order are not configurable through its cipher list. Preserve configured versus negotiated values and veto timing. Use the [authenticated Go TLS profile](architecture.md#transport-ownership) for default-disabled and reporting-only handoff cases. |
| [sip-authentication](coverage.md#sip-authentication) 6, 9, 28–29, 38 | Bind availability to supported implementations and approved policy, independently of the transport build. Go provides [SHA-256](https://pkg.go.dev/crypto/sha256) and [SHA-512/256](https://pkg.go.dev/crypto/sha512#New512_256) independently of OpenSSL. Test the same policy with TLS enabled and disabled. Keep unavailable-algorithm outcomes and the separate optional backend decision. |

### Simplify operation arguments

* [dns-resolution](coverage.md#dns-resolution) 1–2, 9, 14–15, 19, 26, [sip-routing](coverage.md#sip-routing) 25, 27 and [sip-non-invite-transactions](coverage.md#sip-non-invite-transactions) 32. Omit always-zero options, an ineffective timeout parameter and mandatory caller-owned query memory. Use durations for local delays. Preserve cancellation per subscriber, token correlation and the original transaction deadlines. A cache hit must still complete before return where required. A context alone cannot implement a requested synchronous cancellation notification. Keep explicit cancellation for that case.
* [sip-registration](coverage.md#sip-registration) 14, [sip-event-publication](coverage.md#sip-event-publication) 1, 25, 28 and [sip-dialogs](coverage.md#sip-dialogs) 16. A callback closure can retain application context. Keep typed operation identity when callers must compare, cancel or complete it. Test two concurrent requests with distinct caller data. Do not retain an entire frame to keep one token alive.
* [sip-endpoint](coverage.md#sip-endpoint) 31–34, 37–40 and [secure-sockets](coverage.md#secure-sockets) 7–8, 22–24. Preserve distinctions between rejection, inline completion, pending work and later failure. Cancellation of local work cannot retract bytes already sent. Verify raw explicit immediate success without a callback separately from structured inline success.

## Protocol behavior to preserve

Go-specific simplification needs a stopping point. Keep these representative guarantees in the corresponding changes.

* [sip-message-requests](coverage.md#sip-message-requests) 8, [sip-invite-extensions](coverage.md#sip-invite-extensions) 52 and [sip-nat-integration](coverage.md#sip-nat-integration) 1. Preserve duplicate suppression, stopping session timers independently of the dialog and distinct bound and published addresses.
* [sip-header-fields](coverage.md#sip-header-fields) 22, 28–31 and [sip-message-envelope](coverage.md#sip-message-envelope) 27–34. Keep protocol ranges and framing independent of the platform integer width. Validate lengths against the configured budget before conversion to an allocation size.
* [sip-uris](coverage.md#sip-uris) 31 and [text-utilities](coverage.md#text-utilities) 8. The sign of a comparison is meaningful. Removing negative I/O statuses preserves ordering.
* [sip-routing](coverage.md#sip-routing) 19, [sip-authentication](coverage.md#sip-authentication) 38 and [sip-invite-sessions](coverage.md#sip-invite-sessions) 39. DNS discovery policy, optional authentication profiles and SDP interoperability remain separate scope decisions.

## Applying the decisions

In each affected [roadmap change](roadmap.md), identify the source requirement and scenario, record which observations survive, and add an acceptance test for each replacement. Record excluded assertions separately from passing tests. Keep [coverage](coverage.md) at the actual implementation state.
