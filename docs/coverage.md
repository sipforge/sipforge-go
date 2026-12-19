# Handoff coverage

**Approved plan.** All 1,125 source requirements across 34 capabilities have a planned review or implementation owner. The 1,624 source scenarios include cases revised or excluded for Go. Implementation and acceptance tests are planned.

Each heading names the capability. Its source link gives the repository path. Row numbers count requirements in source order within that file. Each linked name identifies the exact requirement and its scenarios. The scenario count includes all stated profiles, even those awaiting a decision in the [architecture](architecture.md#decisions-for-review). The [roadmap](roadmap.md) gives prerequisites and representative acceptance checks.

The change identifies the owner of the full requirement. Earlier work can exercise part of it. Keep the row open until all applicable scenarios have evidence. If a requirement splits, record each change and scenario subset explicitly. For conditional profiles record the decision and tested configuration, including exclusions. An exclusion cannot count as a pass.

Move each row from **Planned** to **In progress** when work begins. Record test package, named test or subtest, covered scenarios, profile and run result in Evidence. Mark **Review-ready** after implementation, tests, docs, validation and independent review. Use **Verified** after acceptance of that evidence and **Archived** after approved sync and a check of the accepted spec. Retain the evidence and archive reference. A dash means no test run recorded.

The [reuse review](stdlib.md) explains the proposed strategy for each requirement. Reuse classifications are design guidance only. The evidence column remains empty until the corresponding acceptance checks run.

The [Go requirements](go-requirements.md) record the approved replacements and exclusions. Original names and counts remain traceable. **Planned** assigns responsibility for documenting the source disposition and testing the retained Go behavior. It does not schedule an excluded API for implementation. Record exclusions explicitly in the owning change and never count the original assertion as a pass.

| Affected changes | Binding interpretation for Go |
| --- | --- |
| 01–02, 06, 08–14, 60, 66, 69 | [Exact slices and counted output](go-requirements.md#buffers-and-scanners) replace terminated input, extra writable bytes, terminated output and scanner error callbacks. |
| 03–04, 23 | [Endpoint ownership](go-requirements.md#omit-host-thread-bookkeeping) replaces thread registration, nested startup, status registration and generic allocation scopes. Preserve cleanup and cancellation. |
| 06–07, 15–22, 25–32, 36–37, 77 | [Go network boundaries](go-requirements.md#network-boundaries) replace raw socket controls, address sizes, signed failure counts, caller-managed deadlines for TLS and transport-dependent Digest availability. |
| 23–24, 32–35, 43–46, 49, 61–65, 74 | [Protected access](go-requirements.md#narrow-manual-lifetime-management) and [one send rule](go-requirements.md#unify-prepared-send-ownership) replace unguarded pointer returns and consumption on rejection. |

## Automatic progress

The maintainer considers caller-driven polling obsolete for Go. [ADR 0002](adr/0002-poll-and-lifetime.md) proposes the replacement semantics below. Keep the original names, links and scenario counts for traceability. The review applies to the listed rows even when only a scenario mentions polling. A planned owner records the disposition of each original clause in its OpenSpec change. Verification applies to the approved Go behavior only. Mark omitted assertions explicitly in the evidence.

**Remove** public poll calls, per-call wait budgets and result counts, caller-controlled batching and polling-thread affinity. **Replace** progress dependent on the next poll with automatic I/O, deadline and completion delivery. **Preserve** protocol behavior, operation identities, cancellation, ownership, required synchronous outcomes and ordering within each owner. Where a scenario polls only to wait, use a completion signal or controlled deadline with a bounded wait. For negative assertions use a barrier after the relevant work has drained.

| Source requirements | Go disposition and acceptance |
| --- | --- |
| [sip-endpoint](#sip-endpoint) 2–5 | Preserve access to operations through endpoint methods and keep service queues and allocation details private. Replace finite poll and wait bounds with independent I/O and timer delivery. A due timer and ready datagram must both complete without another API call. Remove zero-wait checks, returned event counts, thread identity and the prohibition on expiry before polling. |
| [sip-endpoint](#sip-endpoint) 6–7, 16, 38 | Keep timer holds, synchronous exits after quiescence, silence for unhandled traffic and exactly one deferred raw completion. Explicit redispatch of a cloned receive context remains available. |
| [timer-scheduling](#timer-scheduling) 3–9, 11 | Schedule relative to submission. Deliver zero delay asynchronously. Replace waiting for a poll after expiry with a cancellable interval until delivery is claimed. Preserve no early callback, one-shot delivery, inactive state at entry and independent rearming. |
| [timer-scheduling](#timer-scheduling) 12–16, 18 | Omit processing counts and public limit controls including previous-limit results. Bound work internally, prioritize earlier deadlines when making events ready and prevent starvation. Keep earliest-deadline and remaining-delay information independent of polling. Concurrent owners can complete out of order. |
| [runtime-lifecycle](#runtime-lifecycle) 18–21, 23 | Replace poll-return observations with callback completion and hold-release barriers. A paused expiry allows cancellation checks and other ready work. Verify one claim and independent release on rearm. |
| [network-io](#network-io) 11–18, 20–21, 23–27, 29–32, 34–35 | Remove raw poll results (14) and event counts. Deliver pending operations automatically. Preserve immediate versus pending results, stream order and internal per-registration concurrency. Keep manual completion injection confined to tests. Gate close before dispatch to prove read suppression and single send cancellation. |
| [secure-sockets](#secure-sockets) 8–10, 18–21, 24–28 | Await handshake, verification and I/O results directly. Preserve veto timing, callback policy, buffer identity, cancellation and close ordering. |
| [dns-resolution](#dns-resolution) 3, 7 | Drive cold exchanges and retries automatically. Verify cancellation suppresses further transmissions. |
| [sip-transports](#sip-transports) 19, 27, 30–34, 37, 39, 41–43, 47–49 | Verify connection events, framed reads, sends, idle deadlines and final release without calling the endpoint. Keep TLS event order per connection and drop the single-polling-thread assumption. |
| [sip-non-invite-transactions](#sip-non-invite-transactions) 7, 11, 15, 18–19, 21, 26, 36 and [sip-invite-transactions](#sip-invite-transactions) 3, 5, 11–12, 20 | Measure deadlines from the original protocol event. Preserve retransmission, suppression, timeout, terminal order and status through destruction. |
| [sip-registration](#sip-registration) 13, 23, 29, 31 | Verify automatic renewal before grant expiry while application code is idle. Preserve the original callbacks and retry rules. |

## Index

[dns-messages](#dns-messages) | [dns-resolution](#dns-resolution) | [integrity-utilities](#integrity-utilities) | [network-addresses](#network-addresses) | [network-io](#network-io) | [runtime-lifecycle](#runtime-lifecycle) | [secure-sockets](#secure-sockets) | [sip-authentication](#sip-authentication) | [sip-dialog-events](#sip-dialog-events) | [sip-dialogs](#sip-dialogs) | [sip-endpoint](#sip-endpoint) | [sip-event-publication](#sip-event-publication) | [sip-event-subscriptions](#sip-event-subscriptions) | [sip-header-fields](#sip-header-fields) | [sip-invite-extensions](#sip-invite-extensions) | [sip-invite-sessions](#sip-invite-sessions) | [sip-invite-transactions](#sip-invite-transactions) | [sip-message-composition](#sip-message-composition) | [sip-message-envelope](#sip-message-envelope) | [sip-message-requests](#sip-message-requests) | [sip-message-waiting](#sip-message-waiting) | [sip-multipart](#sip-multipart) | [sip-nat-integration](#sip-nat-integration) | [sip-non-invite-transactions](#sip-non-invite-transactions) | [sip-presence](#sip-presence) | [sip-registration](#sip-registration) | [sip-routing](#sip-routing) | [sip-session-recording](#sip-session-recording) | [sip-transfer](#sip-transfer) | [sip-transports](#sip-transports) | [sip-uris](#sip-uris) | [text-utilities](#text-utilities) | [timer-scheduling](#timer-scheduling) | [xml-utilities](#xml-utilities)

## dns-messages

[handoff/openspec/specs/dns-messages/spec.md](../handoff/openspec/specs/dns-messages/spec.md) · [Reuse decisions](stdlib.md#dns-messages)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Standard query envelope](../handoff/openspec/specs/dns-messages/spec.md#L9) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 2 | [Single Internet-class question](../handoff/openspec/specs/dns-messages/spec.md#L19) | 2 | 18 `add-dns-packets` | External | Planned | — |
| 3 | [Query output capacity and length](../handoff/openspec/specs/dns-messages/spec.md#L35) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 4 | [Decoded DNS envelope](../handoff/openspec/specs/dns-messages/spec.md#L46) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 5 | [Decoded question fields](../handoff/openspec/specs/dns-messages/spec.md#L58) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 6 | [Decode status and DNS response flags](../handoff/openspec/specs/dns-messages/spec.md#L68) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 7 | [Incomplete DNS header](../handoff/openspec/specs/dns-messages/spec.md#L79) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 8 | [Decoded message storage lifetime](../handoff/openspec/specs/dns-messages/spec.md#L88) | 1 | 18 `add-dns-packets` | Adapt | Planned | — |
| 9 | [Independent packet duplication](../handoff/openspec/specs/dns-messages/spec.md#L98) | 2 | 18 `add-dns-packets` | Adapt | Planned | — |
| 10 | [Resource record metadata](../handoff/openspec/specs/dns-messages/spec.md#L116) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 11 | [Decoded owner and domain names](../handoff/openspec/specs/dns-messages/spec.md#L126) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 12 | [Decoded Internet address records](../handoff/openspec/specs/dns-messages/spec.md#L139) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 13 | [Decoded Internet domain-name records](../handoff/openspec/specs/dns-messages/spec.md#L149) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 14 | [Decoded Internet SRV records](../handoff/openspec/specs/dns-messages/spec.md#L159) | 2 | 18 `add-dns-packets` | External | Planned | — |
| 15 | [Opaque resource record data](../handoff/openspec/specs/dns-messages/spec.md#L175) | 1 | 18 `add-dns-packets` | External | Planned | — |
| 16 | [Direct address extraction](../handoff/openspec/specs/dns-messages/spec.md#L186) | 1 | 18 `add-dns-packets` | Domain | Planned | — |
| 17 | [Aliased address extraction](../handoff/openspec/specs/dns-messages/spec.md#L197) | 1 | 18 `add-dns-packets` | Domain | Planned | — |
| 18 | [Bounded ordered extraction](../handoff/openspec/specs/dns-messages/spec.md#L208) | 2 | 18 `add-dns-packets` | Domain | Planned | — |
| 19 | [Address extraction failures](../handoff/openspec/specs/dns-messages/spec.md#L225) | 3 | 18 `add-dns-packets` | Domain | Planned | — |
| 20 | [Extracted address result lifetime](../handoff/openspec/specs/dns-messages/spec.md#L247) | 1 | 18 `add-dns-packets` | Domain | Planned | — |

## dns-resolution

[handoff/openspec/specs/dns-resolution/spec.md](../handoff/openspec/specs/dns-resolution/spec.md) · [Reuse decisions](stdlib.md#dns-resolution)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Resolver settings](../handoff/openspec/specs/dns-resolution/spec.md#L11) | 2 | 19 `add-configured-dns` | Domain | Planned | — |
| 2 | [Query submission](../handoff/openspec/specs/dns-resolution/spec.md#L27) | 2 | 19 `add-configured-dns` | Domain | Planned | — |
| 3 | [Caller-driven query progress](../handoff/openspec/specs/dns-resolution/spec.md#L45) | 1 | 19 `add-configured-dns` | Domain | Planned | — |
| 4 | [Outbound UDP question](../handoff/openspec/specs/dns-resolution/spec.md#L56) | 1 | 19 `add-configured-dns` | Domain | Planned | — |
| 5 | [Transaction association](../handoff/openspec/specs/dns-resolution/spec.md#L67) | 2 | 19 `add-configured-dns` | Domain | Planned | — |
| 6 | [Decoded response outcome](../handoff/openspec/specs/dns-resolution/spec.md#L86) | 3 | 19 `add-configured-dns` | Domain | Planned | — |
| 7 | [Bounded retransmission to a silent server](../handoff/openspec/specs/dns-resolution/spec.md#L108) | 1 | 19 `add-configured-dns` | Domain | Planned | — |
| 8 | [Configured server probing](../handoff/openspec/specs/dns-resolution/spec.md#L120) | 2 | 19 `add-configured-dns` | Domain | Planned | — |
| 9 | [Cached query completion](../handoff/openspec/specs/dns-resolution/spec.md#L138) | 2 | 19 `add-configured-dns` | Domain | Planned | — |
| 10 | [Cache and pending query keys](../handoff/openspec/specs/dns-resolution/spec.md#L157) | 1 | 19 `add-configured-dns` | Domain | Planned | — |
| 11 | [Manual DNS cache insertion](../handoff/openspec/specs/dns-resolution/spec.md#L167) | 2 | 19 `add-configured-dns` | Domain | Planned | — |
| 12 | [Cache lifetime and disablement](../handoff/openspec/specs/dns-resolution/spec.md#L183) | 3 | 19 `add-configured-dns` | Domain | Planned | — |
| 13 | [Cache entry count](../handoff/openspec/specs/dns-resolution/spec.md#L207) | 1 | 19 `add-configured-dns` | Domain | Planned | — |
| 14 | [Shared pending query](../handoff/openspec/specs/dns-resolution/spec.md#L217) | 1 | 19 `add-configured-dns` | Domain | Planned | — |
| 15 | [Query subscription cancellation](../handoff/openspec/specs/dns-resolution/spec.md#L229) | 2 | 19 `add-configured-dns` | Domain | Planned | — |
| 16 | [Resolver destruction](../handoff/openspec/specs/dns-resolution/spec.md#L247) | 3 | 19 `add-configured-dns` | Domain | Planned | — |
| 17 | [Cache clear and server reset retention](../handoff/openspec/specs/dns-resolution/spec.md#L269) | 3 | 19 `add-configured-dns` | Domain | Planned | — |
| 18 | [Pending exchanges across clear or reset](../handoff/openspec/specs/dns-resolution/spec.md#L291) | 2 | 19 `add-configured-dns` | Domain | Planned | — |
| 19 | [Service query submission](../handoff/openspec/specs/dns-resolution/spec.md#L310) | 3 | 20 `add-service-resolution` | Domain | Planned | — |
| 20 | [Service endpoint results](../handoff/openspec/specs/dns-resolution/spec.md#L336) | 1 | 20 `add-service-resolution` | Domain | Planned | — |
| 21 | [Additional addresses for service targets](../handoff/openspec/specs/dns-resolution/spec.md#L347) | 2 | 20 `add-service-resolution` | Domain | Planned | — |
| 22 | [Service target address family selection](../handoff/openspec/specs/dns-resolution/spec.md#L365) | 3 | 20 `add-service-resolution` | Domain | Planned | — |
| 23 | [Base-domain fallback after initial name error](../handoff/openspec/specs/dns-resolution/spec.md#L388) | 3 | 20 `add-service-resolution` | Domain | Planned | — |
| 24 | [Base-domain fallback after an empty SRV answer](../handoff/openspec/specs/dns-resolution/spec.md#L413) | 1 | 20 `add-service-resolution` | Domain | Planned | — |
| 25 | [Failure of service target address resolution](../handoff/openspec/specs/dns-resolution/spec.md#L423) | 2 | 20 `add-service-resolution` | Domain | Planned | — |
| 26 | [Service request cancellation](../handoff/openspec/specs/dns-resolution/spec.md#L441) | 2 | 20 `add-service-resolution` | Domain | Planned | — |

## integrity-utilities

[handoff/openspec/specs/integrity-utilities/spec.md](../handoff/openspec/specs/integrity-utilities/spec.md) · [Reuse decisions](stdlib.md#integrity-utilities)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Full MD5 and SHA-1 digest output](../handoff/openspec/specs/integrity-utilities/spec.md#L9) | 1 | 05 `add-integrity-primitives` | Direct | Planned | — |
| 2 | [Incremental digest input](../handoff/openspec/specs/integrity-utilities/spec.md#L21) | 2 | 05 `add-integrity-primitives` | Direct | Planned | — |
| 3 | [Full HMAC output](../handoff/openspec/specs/integrity-utilities/spec.md#L37) | 1 | 05 `add-integrity-primitives` | Direct | Planned | — |
| 4 | [Counted HMAC input](../handoff/openspec/specs/integrity-utilities/spec.md#L49) | 2 | 05 `add-integrity-primitives` | Direct | Planned | — |
| 5 | [HMAC key block boundary](../handoff/openspec/specs/integrity-utilities/spec.md#L65) | 2 | 05 `add-integrity-primitives` | Direct | Planned | — |
| 6 | [Digest context reuse after completion](../handoff/openspec/specs/integrity-utilities/spec.md#L83) | 1 | 05 `add-integrity-primitives` | Direct | Planned | — |
| 7 | [Standard Base64 encoding](../handoff/openspec/specs/integrity-utilities/spec.md#L93) | 2 | 05 `add-integrity-primitives` | Direct | Planned | — |
| 8 | [Standard Base64 decoding](../handoff/openspec/specs/integrity-utilities/spec.md#L107) | 1 | 05 `add-integrity-primitives` | Direct | Planned | — |
| 9 | [Base64 destination sizing](../handoff/openspec/specs/integrity-utilities/spec.md#L116) | 1 | 05 `add-integrity-primitives` | Direct | Planned | — |
| 10 | [Counted Base64 results](../handoff/openspec/specs/integrity-utilities/spec.md#L127) | 2 | 05 `add-integrity-primitives` | Adapt | Planned | — |

## network-addresses

[handoff/openspec/specs/network-addresses/spec.md](../handoff/openspec/specs/network-addresses/spec.md) · [Reuse decisions](stdlib.md#network-addresses)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Numeric address parsing](../handoff/openspec/specs/network-addresses/spec.md#L11) | 4 | 06 `add-address-values` | Direct | Planned | — |
| 2 | [Numeric address byte order](../handoff/openspec/specs/network-addresses/spec.md#L37) | 1 | 06 `add-address-values` | Direct | Planned | — |
| 3 | [Malformed numeric address rejection](../handoff/openspec/specs/network-addresses/spec.md#L46) | 2 | 06 `add-address-values` | Direct | Planned | — |
| 4 | [Numeric address rendering](../handoff/openspec/specs/network-addresses/spec.md#L61) | 1 | 06 `add-address-values` | Direct | Planned | — |
| 5 | [Endpoint family inference](../handoff/openspec/specs/network-addresses/spec.md#L71) | 2 | 06 `add-address-values` | Adapt | Planned | — |
| 6 | [Explicit IPv4 rejects bracketed IPv6 endpoints](../handoff/openspec/specs/network-addresses/spec.md#L88) | 1 | 06 `add-address-values` | Adapt | Planned | — |
| 7 | [Default endpoint port](../handoff/openspec/specs/network-addresses/spec.md#L98) | 1 | 06 `add-address-values` | Adapt | Planned | — |
| 8 | [Wildcard endpoint forms](../handoff/openspec/specs/network-addresses/spec.md#L108) | 2 | 06 `add-address-values` | Adapt | Planned | — |
| 9 | [Decimal endpoint ports](../handoff/openspec/specs/network-addresses/spec.md#L124) | 1 | 06 `add-address-values` | Adapt | Planned | — |
| 10 | [Invalid endpoint port forms](../handoff/openspec/specs/network-addresses/spec.md#L134) | 1 | 06 `add-address-values` | Adapt | Planned | — |
| 11 | [IPv6 endpoint port disambiguation](../handoff/openspec/specs/network-addresses/spec.md#L144) | 2 | 06 `add-address-values` | Adapt | Planned | — |
| 12 | [Unbracketed IPv6 wildcard compatibility](../handoff/openspec/specs/network-addresses/spec.md#L162) | 2 | 06 `add-address-values` | Adapt | Planned | — |
| 13 | [Unmatched opening bracket rejection](../handoff/openspec/specs/network-addresses/spec.md#L178) | 1 | 06 `add-address-values` | Adapt | Planned | — |
| 14 | [Endpoint syntax splitting](../handoff/openspec/specs/network-addresses/spec.md#L188) | 3 | 06 `add-address-values` | Adapt | Planned | — |
| 15 | [Full endpoint host conversion](../handoff/openspec/specs/network-addresses/spec.md#L209) | 1 | 06 `add-address-values` | Adapt | Planned | — |
| 16 | [Numeric IPv6 zone parsing](../handoff/openspec/specs/network-addresses/spec.md#L219) | 1 | 06 `add-address-values` | Direct | Planned | — |
| 17 | [Endpoint rendering options](../handoff/openspec/specs/network-addresses/spec.md#L229) | 2 | 06 `add-address-values` | Adapt | Planned | — |
| 18 | [Endpoint text round trip](../handoff/openspec/specs/network-addresses/spec.md#L247) | 1 | 06 `add-address-values` | Adapt | Planned | — |
| 19 | [Address rendering into caller storage](../handoff/openspec/specs/network-addresses/spec.md#L259) | 1 | 06 `add-address-values` | Adapt | Planned | — |
| 20 | [Disabled IPv6 endpoint parsing](../handoff/openspec/specs/network-addresses/spec.md#L271) | 1 | 06 `add-address-values` | Adapt | Planned | — |
| 21 | [Endpoint comparison](../handoff/openspec/specs/network-addresses/spec.md#L283) | 3 | 06 `add-address-values` | Direct | Planned | — |
| 22 | [Address-only copy](../handoff/openspec/specs/network-addresses/spec.md#L304) | 2 | 06 `add-address-values` | Adapt | Planned | — |
| 23 | [Complete endpoint copy](../handoff/openspec/specs/network-addresses/spec.md#L320) | 2 | 06 `add-address-values` | Adapt | Planned | — |
| 24 | [Same-family endpoint conversion](../handoff/openspec/specs/network-addresses/spec.md#L337) | 1 | 07 `add-host-lookup` | Adapt | Planned | — |
| 25 | [Endpoint conversion with an IPv4-mapping resolver](../handoff/openspec/specs/network-addresses/spec.md#L348) | 1 | 07 `add-host-lookup` | Adapt | Planned | — |
| 26 | [Endpoint conversion when the target family is unavailable](../handoff/openspec/specs/network-addresses/spec.md#L358) | 1 | 07 `add-host-lookup` | Adapt | Planned | — |
| 27 | [Synchronous host lookup family selection](../handoff/openspec/specs/network-addresses/spec.md#L368) | 3 | 07 `add-host-lookup` | Direct | Planned | — |
| 28 | [Synchronous host lookup capacity](../handoff/openspec/specs/network-addresses/spec.md#L390) | 1 | 07 `add-host-lookup` | Adapt | Planned | — |
| 29 | [Synchronous host lookup result retention](../handoff/openspec/specs/network-addresses/spec.md#L401) | 1 | 07 `add-host-lookup` | Adapt | Planned | — |
| 30 | [Host lookup without a service](../handoff/openspec/specs/network-addresses/spec.md#L412) | 1 | 07 `add-host-lookup` | Adapt | Planned | — |
| 31 | [Port update and readback](../handoff/openspec/specs/network-addresses/spec.md#L421) | 1 | 06 `add-address-values` | Direct | Planned | — |
| 32 | [Wildcard detection](../handoff/openspec/specs/network-addresses/spec.md#L432) | 1 | 06 `add-address-values` | Direct | Planned | — |
| 33 | [Synchronous lookup of numeric loopback](../handoff/openspec/specs/network-addresses/spec.md#L443) | 1 | 07 `add-host-lookup` | Direct | Planned | — |
| 34 | [Numeric lookup with a different requested family](../handoff/openspec/specs/network-addresses/spec.md#L453) | 2 | 07 `add-host-lookup` | Adapt | Planned | — |
| 35 | [IPv6 host lookup without IPv6 endpoint parsing](../handoff/openspec/specs/network-addresses/spec.md#L469) | 1 | 07 `add-host-lookup` | Direct | Planned | — |
| 36 | [Legacy IPv4 hostname lookup](../handoff/openspec/specs/network-addresses/spec.md#L479) | 1 | 07 `add-host-lookup` | Direct | Planned | — |
| 37 | [Current host name](../handoff/openspec/specs/network-addresses/spec.md#L489) | 1 | 07 `add-host-lookup` | Direct | Planned | — |
| 38 | [Loopback interface query](../handoff/openspec/specs/network-addresses/spec.md#L499) | 1 | 07 `add-host-lookup` | Adapt | Planned | — |

## network-io

[handoff/openspec/specs/network-io/spec.md](../handoff/openspec/specs/network-io/spec.md) · [Reuse decisions](stdlib.md#network-io)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [IPv4 socket creation](../handoff/openspec/specs/network-io/spec.md#L9) | 2 | 15 `add-transport-sockets` | Adapt | Planned | — |
| 2 | [Local socket binding](../handoff/openspec/specs/network-io/spec.md#L23) | 2 | 15 `add-transport-sockets` | Adapt | Planned | — |
| 3 | [Socket close](../handoff/openspec/specs/network-io/spec.md#L38) | 1 | 15 `add-transport-sockets` | Direct | Planned | — |
| 4 | [Datagram transfer](../handoff/openspec/specs/network-io/spec.md#L48) | 2 | 15 `add-transport-sockets` | Adapt | Planned | — |
| 5 | [Datagram truncation](../handoff/openspec/specs/network-io/spec.md#L65) | 1 | 15 `add-transport-sockets` | Adapt | Planned | — |
| 6 | [Stream listener and accepted connection](../handoff/openspec/specs/network-io/spec.md#L76) | 1 | 15 `add-transport-sockets` | Adapt | Planned | — |
| 7 | [Stream byte counts](../handoff/openspec/specs/network-io/spec.md#L88) | 1 | 15 `add-transport-sockets` | Direct | Planned | — |
| 8 | [Nonblocking socket readiness](../handoff/openspec/specs/network-io/spec.md#L99) | 1 | 15 `add-transport-sockets` | Adapt | Planned | — |
| 9 | [Socket option values](../handoff/openspec/specs/network-io/spec.md#L110) | 1 | 15 `add-transport-sockets` | Adapt | Planned | — |
| 10 | [Raw queue registration](../handoff/openspec/specs/network-io/spec.md#L119) | 1 | 16 `add-async-io` | Domain | Planned | — |
| 11 | [Raw transfer submission](../handoff/openspec/specs/network-io/spec.md#L130) | 3 | 16 `add-async-io` | Domain | Planned | — |
| 12 | [Raw queued receive option](../handoff/openspec/specs/network-io/spec.md#L154) | 1 | 16 `add-async-io` | Domain | Planned | — |
| 13 | [Raw operation identity and lifetime](../handoff/openspec/specs/network-io/spec.md#L165) | 1 | 16 `add-async-io` | Domain | Planned | — |
| 14 | [Raw poll result](../handoff/openspec/specs/network-io/spec.md#L176) | 1 | 16 `add-async-io` | Domain | Planned | — |
| 15 | [Raw transfer completion result](../handoff/openspec/specs/network-io/spec.md#L187) | 3 | 16 `add-async-io` | Domain | Planned | — |
| 16 | [Raw manual completion](../handoff/openspec/specs/network-io/spec.md#L210) | 1 | 16 `add-async-io` | Domain | Planned | — |
| 17 | [Raw stream accept](../handoff/openspec/specs/network-io/spec.md#L222) | 2 | 16 `add-async-io` | Domain | Planned | — |
| 18 | [Raw connect](../handoff/openspec/specs/network-io/spec.md#L239) | 3 | 16 `add-async-io` | Domain | Planned | — |
| 19 | [Raw registration retirement](../handoff/openspec/specs/network-io/spec.md#L263) | 2 | 16 `add-async-io` | Domain | Planned | — |
| 20 | [Raw callback concurrency policy](../handoff/openspec/specs/network-io/spec.md#L280) | 1 | 16 `add-async-io` | Domain | Planned | — |
| 21 | [Active socket creation](../handoff/openspec/specs/network-io/spec.md#L290) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 22 | [Active bound UDP creation](../handoff/openspec/specs/network-io/spec.md#L301) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 23 | [Active receive continuation](../handoff/openspec/specs/network-io/spec.md#L310) | 2 | 17 `add-active-sockets` | Domain | Planned | — |
| 24 | [Active stream read remainder](../handoff/openspec/specs/network-io/spec.md#L328) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 25 | [Active stream read EOF](../handoff/openspec/specs/network-io/spec.md#L338) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 26 | [Active datagram receive result](../handoff/openspec/specs/network-io/spec.md#L348) | 2 | 17 `add-active-sockets` | Domain | Planned | — |
| 27 | [Active stream accept continuation](../handoff/openspec/specs/network-io/spec.md#L363) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 28 | [Active stream accept error status](../handoff/openspec/specs/network-io/spec.md#L374) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 29 | [Active stream connect](../handoff/openspec/specs/network-io/spec.md#L384) | 2 | 17 `add-active-sockets` | Domain | Planned | — |
| 30 | [Active send submission and completion](../handoff/openspec/specs/network-io/spec.md#L400) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 31 | [Active whole stream send](../handoff/openspec/specs/network-io/spec.md#L410) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 32 | [Active callback concurrency policy](../handoff/openspec/specs/network-io/spec.md#L420) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 33 | [Active socket close](../handoff/openspec/specs/network-io/spec.md#L430) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 34 | [Active ready UDP receive on close](../handoff/openspec/specs/network-io/spec.md#L441) | 1 | 17 `add-active-sockets` | Domain | Planned | — |
| 35 | [Active pending stream send on close](../handoff/openspec/specs/network-io/spec.md#L451) | 1 | 17 `add-active-sockets` | Domain | Planned | — |

## runtime-lifecycle

[handoff/openspec/specs/runtime-lifecycle/spec.md](../handoff/openspec/specs/runtime-lifecycle/spec.md) · [Reuse decisions](stdlib.md#runtime-lifecycle)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Main thread registration at startup](../handoff/openspec/specs/runtime-lifecycle/spec.md#L9) | 1 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 2 | [Balanced runtime shutdown](../handoff/openspec/specs/runtime-lifecycle/spec.md#L19) | 1 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 3 | [Final runtime cleanup](../handoff/openspec/specs/runtime-lifecycle/spec.md#L30) | 2 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 4 | [Cleanup registration lifetime](../handoff/openspec/specs/runtime-lifecycle/spec.md#L46) | 1 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 5 | [Worker self-registration](../handoff/openspec/specs/runtime-lifecycle/spec.md#L56) | 1 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 6 | [Worker self-unregistration](../handoff/openspec/specs/runtime-lifecycle/spec.md#L69) | 1 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 7 | [Common status descriptions](../handoff/openspec/specs/runtime-lifecycle/spec.md#L81) | 2 | 03 `add-resource-lifetime` | Adapt | Planned | — |
| 8 | [Bounded status description length](../handoff/openspec/specs/runtime-lifecycle/spec.md#L97) | 1 | 03 `add-resource-lifetime` | Adapt | Planned | — |
| 9 | [Component status availability](../handoff/openspec/specs/runtime-lifecycle/spec.md#L111) | 1 | 23 `add-endpoint-services` | Adapt | Planned | — |
| 10 | [Lifetime of component status availability](../handoff/openspec/specs/runtime-lifecycle/spec.md#L123) | 2 | 23 `add-endpoint-services` | Adapt | Planned | — |
| 11 | [Initial shared resource reference count](../handoff/openspec/specs/runtime-lifecycle/spec.md#L141) | 1 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 12 | [Finalization on last reference release](../handoff/openspec/specs/runtime-lifecycle/spec.md#L152) | 1 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 13 | [Shared resource cleanup handlers](../handoff/openspec/specs/runtime-lifecycle/spec.md#L163) | 1 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 14 | [Concurrent release of the last two references](../handoff/openspec/specs/runtime-lifecycle/spec.md#L174) | 1 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 15 | [Reference held by a synchronized acquisition](../handoff/openspec/specs/runtime-lifecycle/spec.md#L185) | 2 | 03 `add-resource-lifetime` | Domain | Planned | — |
| 16 | [Reference held by a scheduled occurrence](../handoff/openspec/specs/runtime-lifecycle/spec.md#L203) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 17 | [Preservation of a pending occurrence's resource association](../handoff/openspec/specs/runtime-lifecycle/spec.md#L213) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 18 | [Reference release on pending timer cancellation](../handoff/openspec/specs/runtime-lifecycle/spec.md#L225) | 2 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 19 | [Cancellation after expiry callback entry](../handoff/openspec/specs/runtime-lifecycle/spec.md#L245) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 20 | [No repeat delivery during a concurrent poll](../handoff/openspec/specs/runtime-lifecycle/spec.md#L256) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 21 | [Reference lifetime during timer expiry delivery](../handoff/openspec/specs/runtime-lifecycle/spec.md#L268) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 22 | [Destruction of an idle scheduler with caller-owned synchronization](../handoff/openspec/specs/runtime-lifecycle/spec.md#L280) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 23 | [Independent associations when a callback rearms its entry](../handoff/openspec/specs/runtime-lifecycle/spec.md#L291) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |

## secure-sockets

[handoff/openspec/specs/secure-sockets/spec.md](../handoff/openspec/specs/secure-sockets/spec.md) · [Reuse decisions](stdlib.md#secure-sockets)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Secure stream configuration](../handoff/openspec/specs/secure-sockets/spec.md#L9) | 1 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 2 | [Initialized secure stream defaults](../handoff/openspec/specs/secure-sockets/spec.md#L19) | 1 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 3 | [TLS negotiation deadline resources](../handoff/openspec/specs/secure-sockets/spec.md#L31) | 1 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 4 | [Whole-data callback concurrency policy](../handoff/openspec/specs/secure-sockets/spec.md#L41) | 1 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 5 | [Secure endpoint credentials](../handoff/openspec/specs/secure-sockets/spec.md#L51) | 1 | 21 `add-secure-handshake` | Direct | Planned | — |
| 6 | [Secure listener endpoint](../handoff/openspec/specs/secure-sockets/spec.md#L61) | 1 | 21 `add-secure-handshake` | Direct | Planned | — |
| 7 | [Immediate client negotiation result](../handoff/openspec/specs/secure-sockets/spec.md#L70) | 1 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 8 | [Pending client negotiation result](../handoff/openspec/specs/secure-sockets/spec.md#L80) | 2 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 9 | [Server negotiation result](../handoff/openspec/specs/secure-sockets/spec.md#L98) | 2 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 10 | [Peer-local establishment outcome](../handoff/openspec/specs/secure-sockets/spec.md#L114) | 1 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 11 | [Secure socket information](../handoff/openspec/specs/secure-sockets/spec.md#L124) | 1 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 12 | [Client trust enforcement](../handoff/openspec/specs/secure-sockets/spec.md#L138) | 2 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 13 | [Verification status messages](../handoff/openspec/specs/secure-sockets/spec.md#L155) | 1 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 14 | [Server name indication](../handoff/openspec/specs/secure-sockets/spec.md#L165) | 1 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 15 | [Client service identity policy](../handoff/openspec/specs/secure-sockets/spec.md#L175) | 3 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 16 | [Explicit certificate name matching](../handoff/openspec/specs/secure-sockets/spec.md#L199) | 4 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 17 | [Required client certificate](../handoff/openspec/specs/secure-sockets/spec.md#L227) | 2 | 21 `add-secure-handshake` | Direct | Planned | — |
| 18 | [Application verification callback](../handoff/openspec/specs/secure-sockets/spec.md#L243) | 2 | 21 `add-secure-handshake` | Adapt | Planned | — |
| 19 | [Accepted secure socket lifetime](../handoff/openspec/specs/secure-sockets/spec.md#L260) | 1 | 22 `add-secure-io` | Adapt | Planned | — |
| 20 | [Secure stream read start](../handoff/openspec/specs/secure-sockets/spec.md#L271) | 1 | 22 `add-secure-io` | Domain | Planned | — |
| 21 | [Immediate secure send](../handoff/openspec/specs/secure-sockets/spec.md#L282) | 2 | 22 `add-secure-io` | Domain | Planned | — |
| 22 | [Pending secure send lifetime](../handoff/openspec/specs/secure-sockets/spec.md#L298) | 1 | 22 `add-secure-io` | Domain | Planned | — |
| 23 | [Pending secure send result](../handoff/openspec/specs/secure-sockets/spec.md#L308) | 1 | 22 `add-secure-io` | Domain | Planned | — |
| 24 | [Pending secure send cancellation](../handoff/openspec/specs/secure-sockets/spec.md#L320) | 1 | 22 `add-secure-io` | Domain | Planned | — |
| 25 | [Secure stream receive remainder](../handoff/openspec/specs/secure-sockets/spec.md#L331) | 1 | 22 `add-secure-io` | Domain | Planned | — |
| 26 | [Secure read continuation stop](../handoff/openspec/specs/secure-sockets/spec.md#L341) | 1 | 22 `add-secure-io` | Domain | Planned | — |
| 27 | [Secure peer close observation](../handoff/openspec/specs/secure-sockets/spec.md#L351) | 2 | 22 `add-secure-io` | Domain | Planned | — |
| 28 | [Secure close with an undispatched read](../handoff/openspec/specs/secure-sockets/spec.md#L367) | 1 | 22 `add-secure-io` | Domain | Planned | — |

## sip-authentication

[handoff/openspec/specs/sip-authentication/spec.md](../handoff/openspec/specs/sip-authentication/spec.md) · [Reuse decisions](stdlib.md#sip-authentication)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Typed Digest challenges](../handoff/openspec/specs/sip-authentication/spec.md#L9) | 1 | 36 `add-digest-client` | Domain | Planned | — |
| 2 | [Typed Digest credentials](../handoff/openspec/specs/sip-authentication/spec.md#L18) | 1 | 36 `add-digest-client` | Domain | Planned | — |
| 3 | [Independent authentication field copies](../handoff/openspec/specs/sip-authentication/spec.md#L27) | 1 | 36 `add-digest-client` | Domain | Planned | — |
| 4 | [Separate authentication field instances](../handoff/openspec/specs/sip-authentication/spec.md#L36) | 1 | 36 `add-digest-client` | Domain | Planned | — |
| 5 | [Authentication information carriage](../handoff/openspec/specs/sip-authentication/spec.md#L46) | 1 | 36 `add-digest-client` | Domain | Planned | — |
| 6 | [Digest algorithm metadata and availability](../handoff/openspec/specs/sip-authentication/spec.md#L55) | 2 | 36 `add-digest-client` | Adapt | Planned | — |
| 7 | [Client credential installation and realm selection](../handoff/openspec/specs/sip-authentication/spec.md#L70) | 2 | 36 `add-digest-client` | Adapt | Planned | — |
| 8 | [Digest response role](../handoff/openspec/specs/sip-authentication/spec.md#L85) | 1 | 36 `add-digest-client` | Adapt | Planned | — |
| 9 | [Digest proof output](../handoff/openspec/specs/sip-authentication/spec.md#L95) | 1 | 36 `add-digest-client` | Adapt | Planned | — |
| 10 | [Precomputed Digest credential compatibility](../handoff/openspec/specs/sip-authentication/spec.md#L106) | 1 | 36 `add-digest-client` | Adapt | Planned | — |
| 11 | [Digest auth quality of protection](../handoff/openspec/specs/sip-authentication/spec.md#L116) | 2 | 36 `add-digest-client` | Adapt | Planned | — |
| 12 | [Legacy Digest without qop](../handoff/openspec/specs/sip-authentication/spec.md#L131) | 1 | 36 `add-digest-client` | Adapt | Planned | — |
| 13 | [Modern Digest qop](../handoff/openspec/specs/sip-authentication/spec.md#L140) | 1 | 36 `add-digest-client` | Adapt | Planned | — |
| 14 | [Digest challenge choice](../handoff/openspec/specs/sip-authentication/spec.md#L149) | 1 | 36 `add-digest-client` | Adapt | Planned | — |
| 15 | [Multiple applicable Digest realms](../handoff/openspec/specs/sip-authentication/spec.md#L159) | 1 | 36 `add-digest-client` | Adapt | Planned | — |
| 16 | [Challenge preparation refusal](../handoff/openspec/specs/sip-authentication/spec.md#L168) | 1 | 36 `add-digest-client` | Adapt | Planned | — |
| 17 | [Renewal of a prepared request](../handoff/openspec/specs/sip-authentication/spec.md#L177) | 1 | 36 `add-digest-client` | Adapt | Planned | — |
| 18 | [Digest URI with a strict Route](../handoff/openspec/specs/sip-authentication/spec.md#L187) | 1 | 36 `add-digest-client` | Adapt | Planned | — |
| 19 | [Authenticated resubmission identity](../handoff/openspec/specs/sip-authentication/spec.md#L197) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 20 | [Rejected credential and stale nonce](../handoff/openspec/specs/sip-authentication/spec.md#L206) | 1 | 36 `add-digest-client` | Domain | Planned | — |
| 21 | [Initial Digest authorization preference](../handoff/openspec/specs/sip-authentication/spec.md#L217) | 1 | 36 `add-digest-client` | Domain | Planned | — |
| 22 | [Cloned and delegated client credentials](../handoff/openspec/specs/sip-authentication/spec.md#L226) | 2 | 36 `add-digest-client` | Domain | Planned | — |
| 23 | [Server challenge attachment](../handoff/openspec/specs/sip-authentication/spec.md#L240) | 1 | 37 `add-digest-server` | Domain | Planned | — |
| 24 | [Wire order of same-realm Digest offers](../handoff/openspec/specs/sip-authentication/spec.md#L249) | 1 | 37 `add-digest-server` | Domain | Planned | — |
| 25 | [Server challenge parameters](../handoff/openspec/specs/sip-authentication/spec.md#L259) | 2 | 37 `add-digest-server` | Domain | Planned | — |
| 26 | [Select applicable server credentials](../handoff/openspec/specs/sip-authentication/spec.md#L273) | 1 | 37 `add-digest-server` | Domain | Planned | — |
| 27 | [Server credential lookup context](../handoff/openspec/specs/sip-authentication/spec.md#L282) | 1 | 37 `add-digest-server` | Domain | Planned | — |
| 28 | [Server Digest verification success](../handoff/openspec/specs/sip-authentication/spec.md#L291) | 2 | 37 `add-digest-server` | Adapt | Planned | — |
| 29 | [Reject unavailable server algorithms](../handoff/openspec/specs/sip-authentication/spec.md#L305) | 1 | 37 `add-digest-server` | Adapt | Planned | — |
| 30 | [Server proof and account errors](../handoff/openspec/specs/sip-authentication/spec.md#L314) | 1 | 37 `add-digest-server` | Adapt | Planned | — |
| 31 | [Verification result and authorization policy](../handoff/openspec/specs/sip-authentication/spec.md#L323) | 1 | 37 `add-digest-server` | Application | Planned | — |
| 32 | [Deferred challenge notification](../handoff/openspec/specs/sip-authentication/spec.md#L332) | 1 | 38 `add-auth-continuations` | Domain | Planned | — |
| 33 | [Deferred challenge continuation](../handoff/openspec/specs/sip-authentication/spec.md#L342) | 1 | 38 `add-auth-continuations` | Domain | Planned | — |
| 34 | [Abandon a deferred challenge](../handoff/openspec/specs/sip-authentication/spec.md#L351) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 35 | [Named-parameter Bearer representation](../handoff/openspec/specs/sip-authentication/spec.md#L360) | 1 | 39 `add-auth-profiles` | Domain | Planned | — |
| 36 | [Initial Bearer authorization preference](../handoff/openspec/specs/sip-authentication/spec.md#L369) | 1 | 39 `add-auth-profiles` | Domain | Planned | — |
| 37 | [Bearer challenge handling scope](../handoff/openspec/specs/sip-authentication/spec.md#L378) | 1 | 39 `add-auth-profiles` | Domain | Planned | — |
| 38 | [Enabled AKA algorithm profile](../handoff/openspec/specs/sip-authentication/spec.md#L387) | 1 | 39 `add-auth-profiles` | External | Planned | — |
| 39 | [Application-provided AKA response](../handoff/openspec/specs/sip-authentication/spec.md#L397) | 1 | 39 `add-auth-profiles` | Application | Planned | — |
| 40 | [AKA response callback failure](../handoff/openspec/specs/sip-authentication/spec.md#L407) | 1 | 39 `add-auth-profiles` | Application | Planned | — |

## sip-dialog-events

[handoff/openspec/specs/sip-dialog-events/spec.md](../handoff/openspec/specs/sip-dialog-events/spec.md) · [Reuse decisions](stdlib.md#sip-dialog-events)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Dialog event package registration](../handoff/openspec/specs/sip-dialog-events/spec.md#L9) | 1 | 69 `add-dialog-events` | Domain | Planned | — |
| 2 | [Dialog event subscriber initialization](../handoff/openspec/specs/sip-dialog-events/spec.md#L17) | 1 | 69 `add-dialog-events` | Domain | Planned | — |
| 3 | [Dialog SUBSCRIBE envelope](../handoff/openspec/specs/sip-dialog-events/spec.md#L25) | 2 | 69 `add-dialog-events` | Domain | Planned | — |
| 4 | [Dialog SUBSCRIBE Event identity](../handoff/openspec/specs/sip-dialog-events/spec.md#L39) | 2 | 69 `add-dialog-events` | Domain | Planned | — |
| 5 | [Dialog SUBSCRIBE request duration](../handoff/openspec/specs/sip-dialog-events/spec.md#L51) | 2 | 69 `add-dialog-events` | Domain | Planned | — |
| 6 | [Standalone dialog status parsing](../handoff/openspec/specs/sip-dialog-events/spec.md#L64) | 1 | 69 `add-dialog-events` | Domain | Planned | — |
| 7 | [Dialog status root metadata](../handoff/openspec/specs/sip-dialog-events/spec.md#L73) | 1 | 69 `add-dialog-events` | Domain | Planned | — |
| 8 | [First dialog status projection](../handoff/openspec/specs/sip-dialog-events/spec.md#L83) | 1 | 69 `add-dialog-events` | Domain | Planned | — |
| 9 | [Projected dialog fields](../handoff/openspec/specs/sip-dialog-events/spec.md#L93) | 2 | 69 `add-dialog-events` | Domain | Planned | — |
| 10 | [Empty full dialog document](../handoff/openspec/specs/sip-dialog-events/spec.md#L107) | 1 | 69 `add-dialog-events` | Domain | Planned | — |
| 11 | [Dialog document tree](../handoff/openspec/specs/sip-dialog-events/spec.md#L116) | 1 | 69 `add-dialog-events` | Domain | Planned | — |
| 12 | [Dialog status during NOTIFY reception](../handoff/openspec/specs/sip-dialog-events/spec.md#L125) | 1 | 69 `add-dialog-events` | Domain | Planned | — |
| 13 | [Dialog status commit after NOTIFY success](../handoff/openspec/specs/sip-dialog-events/spec.md#L134) | 2 | 69 `add-dialog-events` | Domain | Planned | — |
| 14 | [Dialog subscription lifecycle](../handoff/openspec/specs/sip-dialog-events/spec.md#L148) | 2 | 69 `add-dialog-events` | Domain | Planned | — |
| 15 | [Application-composed dialog notifications](../handoff/openspec/specs/sip-dialog-events/spec.md#L161) | 1 | 69 `add-dialog-events` | Application | Planned | — |
| 16 | [RFC 4235 dialog-info document format](../handoff/openspec/specs/sip-dialog-events/spec.md#L170) | 3 | 69 `add-dialog-events` | Adapt | Planned | — |
| 17 | [RFC 4235 notification media](../handoff/openspec/specs/sip-dialog-events/spec.md#L187) | 1 | 69 `add-dialog-events` | Adapt | Planned | — |
| 18 | [RFC 4235 full notification baseline](../handoff/openspec/specs/sip-dialog-events/spec.md#L196) | 2 | 69 `add-dialog-events` | Application | Planned | — |
| 19 | [RFC 4235 dialog document version generation](../handoff/openspec/specs/sip-dialog-events/spec.md#L209) | 1 | 69 `add-dialog-events` | Application | Planned | — |
| 20 | [RFC 4235 coherent dialog view](../handoff/openspec/specs/sip-dialog-events/spec.md#L217) | 2 | 69 `add-dialog-events` | Application | Planned | — |
| 21 | [RFC 4235 coherent view receive version](../handoff/openspec/specs/sip-dialog-events/spec.md#L231) | 3 | 69 `add-dialog-events` | Application | Planned | — |

## sip-dialogs

[handoff/openspec/specs/sip-dialogs/spec.md](../handoff/openspec/specs/sip-dialogs/spec.md) · [Reuse decisions](stdlib.md#sip-dialogs)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Dialog identity lookup](../handoff/openspec/specs/sip-dialogs/spec.md#L9) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 2 | [Client dialog creation](../handoff/openspec/specs/sip-dialogs/spec.md#L18) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 3 | [Client dialog URI errors](../handoff/openspec/specs/sip-dialogs/spec.md#L27) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 4 | [Client initial routes](../handoff/openspec/specs/sip-dialogs/spec.md#L35) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 5 | [Initial untagged Trying response](../handoff/openspec/specs/sip-dialogs/spec.md#L43) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 6 | [Early INVITE dialog establishment](../handoff/openspec/specs/sip-dialogs/spec.md#L52) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 7 | [Confirming route set replacement](../handoff/openspec/specs/sip-dialogs/spec.md#L61) | 3 | 43 `add-dialog-identity` | Domain | Planned | — |
| 8 | [Client fork identity](../handoff/openspec/specs/sip-dialogs/spec.md#L81) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 9 | [Server dialog creation](../handoff/openspec/specs/sip-dialogs/spec.md#L91) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 10 | [Server route set establishment](../handoff/openspec/specs/sip-dialogs/spec.md#L100) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 11 | [Server dialog creation hold](../handoff/openspec/specs/sip-dialogs/spec.md#L109) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 12 | [Dialog request preparation](../handoff/openspec/specs/sip-dialogs/spec.md#L117) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 13 | [Ordinary dialog request submission](../handoff/openspec/specs/sip-dialogs/spec.md#L126) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 14 | [Dialog send ownership](../handoff/openspec/specs/sip-dialogs/spec.md#L135) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 15 | [Successful INVITE dialog ACK](../handoff/openspec/specs/sip-dialogs/spec.md#L144) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 16 | [Incoming dialog usage dispatch](../handoff/openspec/specs/sip-dialogs/spec.md#L154) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 17 | [Dialog usage state notifications](../handoff/openspec/specs/sip-dialogs/spec.md#L163) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 18 | [Incoming dialog sequence advancement](../handoff/openspec/specs/sip-dialogs/spec.md#L172) | 3 | 44 `add-dialog-usage` | Domain | Planned | — |
| 19 | [Lower dialog sequence rejection](../handoff/openspec/specs/sip-dialogs/spec.md#L190) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 20 | [Confirmed dialog route stability](../handoff/openspec/specs/sip-dialogs/spec.md#L200) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 21 | [Incoming target refresh acceptance](../handoff/openspec/specs/sip-dialogs/spec.md#L208) | 2 | 54 `add-update` | Domain | Planned | — |
| 22 | [Target refresh from a response](../handoff/openspec/specs/sip-dialogs/spec.md#L222) | 3 | 54 `add-update` | Domain | Planned | — |
| 23 | [Dialog lookup ownership](../handoff/openspec/specs/sip-dialogs/spec.md#L241) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 24 | [Pending transactions retain a dialog](../handoff/openspec/specs/sip-dialogs/spec.md#L250) | 1 | 43 `add-dialog-identity` | Domain | Planned | — |
| 25 | [Remote capability membership](../handoff/openspec/specs/sip-dialogs/spec.md#L259) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 26 | [Remote capability updates](../handoff/openspec/specs/sip-dialogs/spec.md#L268) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 27 | [Remote capability set and removal](../handoff/openspec/specs/sip-dialogs/spec.md#L278) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 28 | [Initial server remote capability](../handoff/openspec/specs/sip-dialogs/spec.md#L286) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 29 | [Dialog UDP transport binding](../handoff/openspec/specs/sip-dialogs/spec.md#L294) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 30 | [Dialog Via sent-by override](../handoff/openspec/specs/sip-dialogs/spec.md#L302) | 1 | 44 `add-dialog-usage` | Domain | Planned | — |
| 31 | [Proxy request copy and target](../handoff/openspec/specs/sip-dialogs/spec.md#L311) | 1 | 45 `add-forwarding-helpers` | Domain | Planned | — |
| 32 | [Prepared proxy request Via](../handoff/openspec/specs/sip-dialogs/spec.md#L320) | 1 | 45 `add-forwarding-helpers` | Domain | Planned | — |
| 33 | [Default proxy branch reproducibility](../handoff/openspec/specs/sip-dialogs/spec.md#L329) | 1 | 45 `add-forwarding-helpers` | Domain | Planned | — |
| 34 | [Proxy preparation hop count](../handoff/openspec/specs/sip-dialogs/spec.md#L337) | 1 | 45 `add-forwarding-helpers` | Domain | Planned | — |
| 35 | [Proxy forwarding eligibility](../handoff/openspec/specs/sip-dialogs/spec.md#L345) | 1 | 45 `add-forwarding-helpers` | Domain | Planned | — |
| 36 | [Proxy response top Via removal](../handoff/openspec/specs/sip-dialogs/spec.md#L353) | 1 | 45 `add-forwarding-helpers` | Domain | Planned | — |
| 37 | [Proxy copy ownership](../handoff/openspec/specs/sip-dialogs/spec.md#L362) | 1 | 45 `add-forwarding-helpers` | Domain | Planned | — |
| 38 | [Proxy response forwarding boundary](../handoff/openspec/specs/sip-dialogs/spec.md#L370) | 1 | 45 `add-forwarding-helpers` | Domain | Planned | — |

## sip-endpoint

[handoff/openspec/specs/sip-endpoint/spec.md](../handoff/openspec/specs/sip-endpoint/spec.md) · [Reuse decisions](stdlib.md#sip-endpoint)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Endpoint creation and identity](../handoff/openspec/specs/sip-endpoint/spec.md#L9) | 2 | 23 `add-endpoint-services` | Domain | Planned | — |
| 2 | [Endpoint service access](../handoff/openspec/specs/sip-endpoint/spec.md#L23) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 3 | [Finite endpoint polling](../handoff/openspec/specs/sip-endpoint/spec.md#L33) | 3 | 23 `add-endpoint-services` | Domain | Planned | — |
| 4 | [Poll wait and timer deadline](../handoff/openspec/specs/sip-endpoint/spec.md#L54) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 5 | [Endpoint one-shot timer processing](../handoff/openspec/specs/sip-endpoint/spec.md#L65) | 2 | 23 `add-endpoint-services` | Domain | Planned | — |
| 6 | [Shared resource ownership for endpoint timers](../handoff/openspec/specs/sip-endpoint/spec.md#L82) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 7 | [Endpoint exit callbacks](../handoff/openspec/specs/sip-endpoint/spec.md#L93) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 8 | [Module registration and identity](../handoff/openspec/specs/sip-endpoint/spec.md#L104) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 9 | [Module registration failures](../handoff/openspec/specs/sip-endpoint/spec.md#L114) | 2 | 23 `add-endpoint-services` | Domain | Planned | — |
| 10 | [Explicit module removal](../handoff/openspec/specs/sip-endpoint/spec.md#L130) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 11 | [Module removal failures](../handoff/openspec/specs/sip-endpoint/spec.md#L140) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 12 | [Module lifecycle on quiescent endpoint destruction](../handoff/openspec/specs/sip-endpoint/spec.md#L150) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 13 | [Inbound module dispatch](../handoff/openspec/specs/sip-endpoint/spec.md#L160) | 2 | 26 `add-udp-dispatch` | Domain | Planned | — |
| 14 | [Manual receive dispatch position](../handoff/openspec/specs/sip-endpoint/spec.md#L175) | 2 | 26 `add-udp-dispatch` | Domain | Planned | — |
| 15 | [Receive context retention](../handoff/openspec/specs/sip-endpoint/spec.md#L191) | 1 | 26 `add-udp-dispatch` | Domain | Planned | — |
| 16 | [Unhandled ingress without protocol handlers](../handoff/openspec/specs/sip-endpoint/spec.md#L201) | 2 | 26 `add-udp-dispatch` | Domain | Planned | — |
| 17 | [Outbound module dispatch](../handoff/openspec/specs/sip-endpoint/spec.md#L217) | 1 | 26 `add-udp-dispatch` | Domain | Planned | — |
| 18 | [Outbound module veto](../handoff/openspec/specs/sip-endpoint/spec.md#L227) | 1 | 26 `add-udp-dispatch` | Domain | Planned | — |
| 19 | [Structured transmit hook mutation](../handoff/openspec/specs/sip-endpoint/spec.md#L236) | 1 | 26 `add-udp-dispatch` | Domain | Planned | — |
| 20 | [Endpoint capability membership](../handoff/openspec/specs/sip-endpoint/spec.md#L245) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 21 | [Endpoint capability registration lifetime](../handoff/openspec/specs/sip-endpoint/spec.md#L255) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 22 | [Endpoint capability capacity refusal](../handoff/openspec/specs/sip-endpoint/spec.md#L264) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 23 | [Independent request construction from values](../handoff/openspec/specs/sip-endpoint/spec.md#L274) | 1 | 24 `add-endpoint-messages` | Domain | Planned | — |
| 24 | [Automatic request identity](../handoff/openspec/specs/sip-endpoint/spec.md#L283) | 1 | 24 `add-endpoint-messages` | Domain | Planned | — |
| 25 | [Typed request input ownership](../handoff/openspec/specs/sip-endpoint/spec.md#L293) | 1 | 24 `add-endpoint-messages` | Domain | Planned | — |
| 26 | [Counted request text body](../handoff/openspec/specs/sip-endpoint/spec.md#L303) | 1 | 24 `add-endpoint-messages` | Domain | Planned | — |
| 27 | [Request preparation errors](../handoff/openspec/specs/sip-endpoint/spec.md#L312) | 2 | 24 `add-endpoint-messages` | Domain | Planned | — |
| 28 | [Minimal response construction](../handoff/openspec/specs/sip-endpoint/spec.md#L326) | 1 | 24 `add-endpoint-messages` | Domain | Planned | — |
| 29 | [Response To tag selection](../handoff/openspec/specs/sip-endpoint/spec.md#L336) | 2 | 24 `add-endpoint-messages` | Domain | Planned | — |
| 30 | [Stateless request transport submission](../handoff/openspec/specs/sip-endpoint/spec.md#L351) | 1 | 32 `add-stateless-sends` | Domain | Planned | — |
| 31 | [Stateless structured send completion](../handoff/openspec/specs/sip-endpoint/spec.md#L361) | 2 | 32 `add-stateless-sends` | Domain | Planned | — |
| 32 | [Synchronous stateless request rejection](../handoff/openspec/specs/sip-endpoint/spec.md#L378) | 1 | 32 `add-stateless-sends` | Domain | Planned | — |
| 33 | [Accepted request resolution failure](../handoff/openspec/specs/sip-endpoint/spec.md#L387) | 1 | 32 `add-stateless-sends` | Domain | Planned | — |
| 34 | [Local candidate retry permission](../handoff/openspec/specs/sip-endpoint/spec.md#L397) | 2 | 32 `add-stateless-sends` | Domain | Planned | — |
| 35 | [Stateless response transport selection](../handoff/openspec/specs/sip-endpoint/spec.md#L411) | 2 | 32 `add-stateless-sends` | Domain | Planned | — |
| 36 | [Combined stateless response preparation and sending](../handoff/openspec/specs/sip-endpoint/spec.md#L427) | 1 | 32 `add-stateless-sends` | Domain | Planned | — |
| 37 | [Counted raw endpoint transmission](../handoff/openspec/specs/sip-endpoint/spec.md#L437) | 1 | 32 `add-stateless-sends` | Domain | Planned | — |
| 38 | [Explicit raw transmission completion](../handoff/openspec/specs/sip-endpoint/spec.md#L447) | 2 | 32 `add-stateless-sends` | Domain | Planned | — |
| 39 | [Raw SIP URI location and inline completion](../handoff/openspec/specs/sip-endpoint/spec.md#L461) | 2 | 32 `add-stateless-sends` | Domain | Planned | — |
| 40 | [Deferred raw URI completion](../handoff/openspec/specs/sip-endpoint/spec.md#L475) | 2 | 32 `add-stateless-sends` | Domain | Planned | — |

## sip-event-publication

[handoff/openspec/specs/sip-event-publication/spec.md](../handoff/openspec/specs/sip-event-publication/spec.md) · [Reuse decisions](stdlib.md#sip-event-publication)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Publication client configuration](../handoff/openspec/specs/sip-event-publication/spec.md#L9) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 2 | [Invalid publication addresses](../handoff/openspec/specs/sip-event-publication/spec.md#L19) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 3 | [Prepare before sending](../handoff/openspec/specs/sip-event-publication/spec.md#L28) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 4 | [Initial publication](../handoff/openspec/specs/sip-event-publication/spec.md#L39) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 5 | [Publication modification](../handoff/openspec/specs/sip-event-publication/spec.md#L49) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 6 | [Publication refresh](../handoff/openspec/specs/sip-event-publication/spec.md#L59) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 7 | [Publication removal](../handoff/openspec/specs/sip-event-publication/spec.md#L69) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 8 | [Requested expiry](../handoff/openspec/specs/sip-event-publication/spec.md#L79) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 9 | [Expiry preference updates](../handoff/openspec/specs/sip-event-publication/spec.md#L88) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 10 | [Publication route selection](../handoff/openspec/specs/sip-event-publication/spec.md#L99) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 11 | [Out-of-dialog publication](../handoff/openspec/specs/sip-event-publication/spec.md#L108) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 12 | [Independent request identity](../handoff/openspec/specs/sip-event-publication/spec.md#L118) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 13 | [Configured request headers](../handoff/openspec/specs/sip-event-publication/spec.md#L128) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 14 | [Transport-specific Via override](../handoff/openspec/specs/sip-event-publication/spec.md#L139) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 15 | [Successful grant and entity tag](../handoff/openspec/specs/sip-event-publication/spec.md#L148) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 16 | [Opaque condition on dispatch](../handoff/openspec/specs/sip-event-publication/spec.md#L159) | 2 | 64 `add-publication-client` | Domain | Planned | — |
| 17 | [Incomplete successful response](../handoff/openspec/specs/sip-event-publication/spec.md#L175) | 3 | 64 `add-publication-client` | Domain | Planned | — |
| 18 | [Expired publication condition](../handoff/openspec/specs/sip-event-publication/spec.md#L197) | 2 | 64 `add-publication-client` | Domain | Planned | — |
| 19 | [Failed condition](../handoff/openspec/specs/sip-event-publication/spec.md#L212) | 2 | 64 `add-publication-client` | Domain | Planned | — |
| 20 | [Conditional operation without a usable tag](../handoff/openspec/specs/sip-event-publication/spec.md#L228) | 1 | 64 `add-publication-client` | Domain | Planned | — |
| 21 | [New requests for the same Request-URI](../handoff/openspec/specs/sip-event-publication/spec.md#L238) | 2 | 64 `add-publication-client` | Domain | Planned | — |
| 22 | [Submission and busy policy](../handoff/openspec/specs/sip-event-publication/spec.md#L254) | 1 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 23 | [Deferred dispatch order](../handoff/openspec/specs/sip-event-publication/spec.md#L264) | 1 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 24 | [Submitted request ownership](../handoff/openspec/specs/sip-event-publication/spec.md#L275) | 1 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 25 | [Publication completion context](../handoff/openspec/specs/sip-event-publication/spec.md#L285) | 1 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 26 | [Non-INVITE timeout completion](../handoff/openspec/specs/sip-event-publication/spec.md#L295) | 1 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 27 | [Local send failure](../handoff/openspec/specs/sip-event-publication/spec.md#L306) | 1 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 28 | [Destruction of a publication client](../handoff/openspec/specs/sip-event-publication/spec.md#L315) | 2 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 29 | [Automatic refresh scheduling](../handoff/openspec/specs/sip-event-publication/spec.md#L330) | 2 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 30 | [Renewal interval reporting](../handoff/openspec/specs/sip-event-publication/spec.md#L347) | 4 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 31 | [Stop automatic renewal during preparation](../handoff/openspec/specs/sip-event-publication/spec.md#L376) | 2 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 32 | [Failed automatic refresh](../handoff/openspec/specs/sip-event-publication/spec.md#L393) | 1 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 33 | [Expose interval too brief](../handoff/openspec/specs/sip-event-publication/spec.md#L402) | 1 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 34 | [PUBLISH authentication credentials](../handoff/openspec/specs/sip-event-publication/spec.md#L413) | 1 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 35 | [Authenticated continuation of a PUBLISH](../handoff/openspec/specs/sip-event-publication/spec.md#L424) | 2 | 65 `add-publication-lifecycle` | Domain | Planned | — |
| 36 | [Unusable publication challenge](../handoff/openspec/specs/sip-event-publication/spec.md#L441) | 1 | 65 `add-publication-lifecycle` | Domain | Planned | — |

## sip-event-subscriptions

[handoff/openspec/specs/sip-event-subscriptions/spec.md](../handoff/openspec/specs/sip-event-subscriptions/spec.md) · [Reuse decisions](stdlib.md#sip-event-subscriptions)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Endpoint event package registration](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L9) | 1 | 61 `add-event-packages` | Domain | Planned | — |
| 2 | [Duplicate event registration](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L17) | 1 | 61 `add-event-packages` | Domain | Planned | — |
| 3 | [Registered package advertisement](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L26) | 1 | 61 `add-event-packages` | Domain | Planned | — |
| 4 | [Event header data](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L37) | 2 | 61 `add-event-packages` | Domain | Planned | — |
| 5 | [Event request header presence](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L50) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 6 | [Initial SUBSCRIBE admission](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L59) | 2 | 61 `add-event-packages` | Domain | Planned | — |
| 7 | [Package content and policy](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L71) | 2 | 63 `add-notifier` | Domain | Planned | — |
| 8 | [Subscriber creation](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L85) | 1 | 61 `add-event-packages` | Domain | Planned | — |
| 9 | [SUBSCRIBE preparation](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L95) | 1 | 61 `add-event-packages` | Domain | Planned | — |
| 10 | [Prepared request ownership](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L105) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 11 | [Initial SUBSCRIBE transaction state](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L114) | 2 | 62 `add-subscriber` | Domain | Planned | — |
| 12 | [Legacy 202 reception](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L128) | 2 | 62 `add-subscriber` | Domain | Planned | — |
| 13 | [Initial SUBSCRIBE failure](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L140) | 2 | 62 `add-subscriber` | Domain | Planned | — |
| 14 | [Exact subscription identity](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L152) | 4 | 62 `add-subscriber` | Domain | Planned | — |
| 15 | [Opt-in Event ID adoption](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L176) | 1 | 62 `add-subscriber` | Domain | Planned | — |
| 16 | [NOTIFY dispatch failures](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L186) | 1 | 62 `add-subscriber` | Domain | Planned | — |
| 17 | [Initial subscriber dialog routes](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L196) | 3 | 62 `add-subscriber` | Domain | Planned | — |
| 18 | [NOTIFY response selection](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L214) | 2 | 62 `add-subscriber` | Domain | Planned | — |
| 19 | [Subscriber notification state](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L228) | 2 | 62 `add-subscriber` | Domain | Planned | — |
| 20 | [Accepted remote termination](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L241) | 1 | 62 `add-subscriber` | Domain | Planned | — |
| 21 | [Subscriber expiry and renewal interval](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L250) | 2 | 62 `add-subscriber` | Domain | Planned | — |
| 22 | [Subscriber renewal control](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L265) | 3 | 62 `add-subscriber` | Domain | Planned | — |
| 23 | [Subscriber Timer N](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L283) | 2 | 62 `add-subscriber` | Domain | Planned | — |
| 24 | [Subscriber refresh failure](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L296) | 1 | 62 `add-subscriber` | Domain | Planned | — |
| 25 | [Subscriber unsubscription wait](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L306) | 3 | 62 `add-subscriber` | Domain | Planned | — |
| 26 | [Subscriber initial fetch state](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L325) | 2 | 62 `add-subscriber` | Domain | Planned | — |
| 27 | [Subscriber wait after rejected NOTIFY](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L339) | 1 | 62 `add-subscriber` | Domain | Planned | — |
| 28 | [CANCEL of a subscription transaction](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L347) | 1 | 62 `add-subscriber` | Domain | Planned | — |
| 29 | [Notifier allocation and expiry selection](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L357) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 30 | [Notifier short interval rejection](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L366) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 31 | [Initial notifier acceptance](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L375) | 2 | 63 `add-notifier` | Domain | Planned | — |
| 32 | [Notifier preparation](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L391) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 33 | [Notification expiry and reason fields](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L401) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 34 | [Notifier submission state](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L410) | 2 | 63 `add-notifier` | Domain | Planned | — |
| 35 | [Notifier refresh response selection](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L424) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 36 | [Notifier refresh confirmation](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L433) | 2 | 63 `add-notifier` | Domain | Planned | — |
| 37 | [Notifier in-dialog unsubscribe](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L447) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 38 | [Notifier expiry and initial fetch](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L456) | 2 | 63 `add-notifier` | Domain | Planned | — |
| 39 | [Notifier recovery timeout control](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L468) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 40 | [Notifier failure removal](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L476) | 2 | 63 `add-notifier` | Domain | Planned | — |
| 41 | [Terminal transaction lifetime](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L488) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 42 | [Local termination control](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L497) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 43 | [Subscription retention and scoped context](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L505) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 44 | [Shared dialog survival](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L515) | 1 | 63 `add-notifier` | Domain | Planned | — |
| 45 | [Initial subscription branch admission](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L526) | 2 | 62 `add-subscriber` | Domain | Planned | — |
| 46 | [Independent subscription branch state](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L543) | 2 | 62 `add-subscriber` | Domain | Planned | — |
| 47 | [Package-specific subscription branches](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L560) | 2 | 70 `add-message-waiting` | Domain | Planned | — |
| 48 | [Subscription dialog selection with GRUU](../handoff/openspec/specs/sip-event-subscriptions/spec.md#L579) | 3 | 63 `add-notifier` | Domain | Planned | — |

## sip-header-fields

[handoff/openspec/specs/sip-header-fields/spec.md](../handoff/openspec/specs/sip-header-fields/spec.md) · [Reuse decisions](stdlib.md#sip-header-fields)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Typed header names](../handoff/openspec/specs/sip-header-fields/spec.md#L9) | 1 | 13 `add-entity-fields` | Domain | Planned | — |
| 2 | [Compact output selection](../handoff/openspec/specs/sip-header-fields/spec.md#L17) | 4 | 13 `add-entity-fields` | Domain | Planned | — |
| 3 | [Singleton header wire form](../handoff/openspec/specs/sip-header-fields/spec.md#L40) | 2 | 13 `add-entity-fields` | Domain | Planned | — |
| 4 | [Header parameter uniqueness on the wire](../handoff/openspec/specs/sip-header-fields/spec.md#L52) | 1 | 13 `add-entity-fields` | Domain | Planned | — |
| 5 | [Structural retention of repeated singletons](../handoff/openspec/specs/sip-header-fields/spec.md#L60) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 6 | [Address and hop list expansion](../handoff/openspec/specs/sip-header-fields/spec.md#L68) | 3 | 12 `add-routing-fields` | Domain | Planned | — |
| 7 | [Header address parameter scope](../handoff/openspec/specs/sip-header-fields/spec.md#L85) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 8 | [From and To tags](../handoff/openspec/specs/sip-header-fields/spec.md#L94) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 9 | [Address serialization](../handoff/openspec/specs/sip-header-fields/spec.md#L102) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 10 | [Incomplete header address](../handoff/openspec/specs/sip-header-fields/spec.md#L110) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 11 | [Contact wildcard wire form](../handoff/openspec/specs/sip-header-fields/spec.md#L118) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 12 | [Typed Contact wildcard](../handoff/openspec/specs/sip-header-fields/spec.md#L126) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 13 | [Parsed Contact preference](../handoff/openspec/specs/sip-header-fields/spec.md#L135) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 14 | [Contact preference wire syntax](../handoff/openspec/specs/sip-header-fields/spec.md#L143) | 2 | 12 `add-routing-fields` | Domain | Planned | — |
| 15 | [Contact expiry interval](../handoff/openspec/specs/sip-header-fields/spec.md#L155) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 16 | [Route name-address wire form](../handoff/openspec/specs/sip-header-fields/spec.md#L163) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 17 | [Via protocol and transport](../handoff/openspec/specs/sip-header-fields/spec.md#L172) | 2 | 12 `add-routing-fields` | Domain | Planned | — |
| 18 | [Via sent-by address](../handoff/openspec/specs/sip-header-fields/spec.md#L185) | 2 | 12 `add-routing-fields` | Domain | Planned | — |
| 19 | [Via standard and extension parameters](../handoff/openspec/specs/sip-header-fields/spec.md#L199) | 2 | 12 `add-routing-fields` | Domain | Planned | — |
| 20 | [Via response port states](../handoff/openspec/specs/sip-header-fields/spec.md#L212) | 3 | 12 `add-routing-fields` | Domain | Planned | — |
| 21 | [Call-ID identifier](../handoff/openspec/specs/sip-header-fields/spec.md#L229) | 2 | 12 `add-routing-fields` | Domain | Planned | — |
| 22 | [CSeq sequence and method](../handoff/openspec/specs/sip-header-fields/spec.md#L241) | 2 | 12 `add-routing-fields` | Domain | Planned | — |
| 23 | [Bounded typed field writing](../handoff/openspec/specs/sip-header-fields/spec.md#L254) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 24 | [Independent Contact copy](../handoff/openspec/specs/sip-header-fields/spec.md#L264) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 25 | [Typed capability list rows](../handoff/openspec/specs/sip-header-fields/spec.md#L273) | 5 | 13 `add-entity-fields` | Adapt | Planned | — |
| 26 | [Capability list wire syntax](../handoff/openspec/specs/sip-header-fields/spec.md#L298) | 2 | 13 `add-entity-fields` | Adapt | Planned | — |
| 27 | [Explicit empty capability list](../handoff/openspec/specs/sip-header-fields/spec.md#L310) | 1 | 13 `add-entity-fields` | Adapt | Planned | — |
| 28 | [Forwarding count](../handoff/openspec/specs/sip-header-fields/spec.md#L318) | 2 | 13 `add-entity-fields` | Adapt | Planned | — |
| 29 | [Expiration header intervals](../handoff/openspec/specs/sip-header-fields/spec.md#L330) | 2 | 13 `add-entity-fields` | Adapt | Planned | — |
| 30 | [Retry-After value](../handoff/openspec/specs/sip-header-fields/spec.md#L342) | 3 | 13 `add-entity-fields` | Adapt | Planned | — |
| 31 | [Typed Content-Length value](../handoff/openspec/specs/sip-header-fields/spec.md#L360) | 2 | 13 `add-entity-fields` | Adapt | Planned | — |
| 32 | [Typed Content-Type value](../handoff/openspec/specs/sip-header-fields/spec.md#L372) | 3 | 13 `add-entity-fields` | Domain | Planned | — |
| 33 | [Media type comparison modes](../handoff/openspec/specs/sip-header-fields/spec.md#L389) | 3 | 13 `add-entity-fields` | Domain | Planned | — |
| 34 | [Copying typed list and media fields](../handoff/openspec/specs/sip-header-fields/spec.md#L405) | 2 | 13 `add-entity-fields` | Domain | Planned | — |
| 35 | [Registering a header value parser](../handoff/openspec/specs/sip-header-fields/spec.md#L418) | 2 | 23 `add-endpoint-services` | Domain | Planned | — |
| 36 | [Registered parser callback contract](../handoff/openspec/specs/sip-header-fields/spec.md#L432) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 37 | [Registered parser syntax failure](../handoff/openspec/specs/sip-header-fields/spec.md#L442) | 3 | 23 `add-endpoint-services` | Domain | Planned | — |
| 38 | [Registration lifetime](../handoff/openspec/specs/sip-header-fields/spec.md#L463) | 1 | 23 `add-endpoint-services` | Domain | Planned | — |
| 39 | [Generic fallback for unregistered names](../handoff/openspec/specs/sip-header-fields/spec.md#L473) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 40 | [Constructed generic field values](../handoff/openspec/specs/sip-header-fields/spec.md#L481) | 1 | 10 `add-message-envelope` | Adapt | Planned | — |
| 41 | [Generic string field ownership](../handoff/openspec/specs/sip-header-fields/spec.md#L490) | 1 | 10 `add-message-envelope` | Adapt | Planned | — |
| 42 | [Generic string field copies](../handoff/openspec/specs/sip-header-fields/spec.md#L498) | 2 | 10 `add-message-envelope` | Adapt | Planned | — |

## sip-invite-extensions

[handoff/openspec/specs/sip-invite-extensions/spec.md](../handoff/openspec/specs/sip-invite-extensions/spec.md) · [Reuse decisions](stdlib.md#sip-invite-extensions)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Endpoint reliability advertisement](../handoff/openspec/specs/sip-invite-extensions/spec.md#L9) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 2 | [Client reliability policy](../handoff/openspec/specs/sip-invite-extensions/spec.md#L18) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 3 | [Server reliability policy verification](../handoff/openspec/specs/sip-invite-extensions/spec.md#L27) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 4 | [Reliable provisional selection](../handoff/openspec/specs/sip-invite-extensions/spec.md#L37) | 2 | 53 `add-reliable-progress` | Domain | Planned | — |
| 5 | [Reliable response sequence numbers](../handoff/openspec/specs/sip-invite-extensions/spec.md#L52) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 6 | [Outstanding reliable progress](../handoff/openspec/specs/sip-invite-extensions/spec.md#L62) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 7 | [Reliable provisional retransmission](../handoff/openspec/specs/sip-invite-extensions/spec.md#L72) | 2 | 53 `add-reliable-progress` | Domain | Planned | — |
| 8 | [Automatic PRACK generation](../handoff/openspec/specs/sip-invite-extensions/spec.md#L87) | 2 | 53 `add-reliable-progress` | Domain | Planned | — |
| 9 | [Reliable response reception order](../handoff/openspec/specs/sip-invite-extensions/spec.md#L102) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 10 | [PRACK matching and response](../handoff/openspec/specs/sip-invite-extensions/spec.md#L112) | 2 | 53 `add-reliable-progress` | Domain | Planned | — |
| 11 | [PRACK transaction isolation](../handoff/openspec/specs/sip-invite-extensions/spec.md#L128) | 2 | 53 `add-reliable-progress` | Domain | Planned | — |
| 12 | [Successful INVITE final gating](../handoff/openspec/specs/sip-invite-extensions/spec.md#L143) | 2 | 53 `add-reliable-progress` | Domain | Planned | — |
| 13 | [Reliable progress after INVITE finalization](../handoff/openspec/specs/sip-invite-extensions/spec.md#L158) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 14 | [Negotiated SDP placement precedence](../handoff/openspec/specs/sip-invite-extensions/spec.md#L168) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 15 | [Reliable answer to an INVITE offer](../handoff/openspec/specs/sip-invite-extensions/spec.md#L178) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 16 | [Reliable offer for an offerless INVITE](../handoff/openspec/specs/sip-invite-extensions/spec.md#L188) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 17 | [New offer in received PRACK](../handoff/openspec/specs/sip-invite-extensions/spec.md#L198) | 1 | 53 `add-reliable-progress` | Domain | Planned | — |
| 18 | [Preserve newer descriptions when INVITE completes](../handoff/openspec/specs/sip-invite-extensions/spec.md#L208) | 1 | 54 `add-update` | Domain | Planned | — |
| 19 | [UPDATE capability and dialog eligibility](../handoff/openspec/specs/sip-invite-extensions/spec.md#L218) | 2 | 54 `add-update` | Domain | Planned | — |
| 20 | [Offered UPDATE operation](../handoff/openspec/specs/sip-invite-extensions/spec.md#L233) | 1 | 54 `add-update` | Domain | Planned | — |
| 21 | [Bodyless UPDATE](../handoff/openspec/specs/sip-invite-extensions/spec.md#L243) | 1 | 54 `add-update` | Domain | Planned | — |
| 22 | [Early UPDATE offer eligibility](../handoff/openspec/specs/sip-invite-extensions/spec.md#L253) | 2 | 54 `add-update` | Domain | Planned | — |
| 23 | [New local offer exclusion](../handoff/openspec/specs/sip-invite-extensions/spec.md#L267) | 1 | 54 `add-update` | Domain | Planned | — |
| 24 | [Incoming offer collision with local offer](../handoff/openspec/specs/sip-invite-extensions/spec.md#L276) | 2 | 54 `add-update` | Domain | Planned | — |
| 25 | [Incoming offer collision with remote offer](../handoff/openspec/specs/sip-invite-extensions/spec.md#L290) | 1 | 54 `add-update` | Domain | Planned | — |
| 26 | [Overlapping incoming UPDATE transactions](../handoff/openspec/specs/sip-invite-extensions/spec.md#L300) | 2 | 54 `add-update` | Domain | Planned | — |
| 27 | [Receiving an admissible UPDATE offer](../handoff/openspec/specs/sip-invite-extensions/spec.md#L316) | 1 | 54 `add-update` | Domain | Planned | — |
| 28 | [Rejecting an unacceptable UPDATE offer](../handoff/openspec/specs/sip-invite-extensions/spec.md#L326) | 1 | 54 `add-update` | Domain | Planned | — |
| 29 | [UPDATE offer completion isolation](../handoff/openspec/specs/sip-invite-extensions/spec.md#L335) | 2 | 54 `add-update` | Domain | Planned | — |
| 30 | [UPDATE terminal dialog failures](../handoff/openspec/specs/sip-invite-extensions/spec.md#L349) | 1 | 54 `add-update` | Domain | Planned | — |
| 31 | [Optional UPDATE retry after collision](../handoff/openspec/specs/sip-invite-extensions/spec.md#L358) | 1 | 54 `add-update` | Domain | Planned | — |
| 32 | [UPDATE target refresh](../handoff/openspec/specs/sip-invite-extensions/spec.md#L368) | 3 | 54 `add-update` | Domain | Planned | — |
| 33 | [Session timer policy and settings](../handoff/openspec/specs/sip-invite-extensions/spec.md#L389) | 2 | 55 `add-session-timers` | Domain | Planned | — |
| 34 | [Initial timer advertisement and proposal](../handoff/openspec/specs/sip-invite-extensions/spec.md#L403) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 35 | [Required timer verification](../handoff/openspec/specs/sip-invite-extensions/spec.md#L412) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 36 | [Session timer field interpretation](../handoff/openspec/specs/sip-invite-extensions/spec.md#L421) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 37 | [Accepted timer interval](../handoff/openspec/specs/sip-invite-extensions/spec.md#L430) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 38 | [Refresher selection and interpretation](../handoff/openspec/specs/sip-invite-extensions/spec.md#L439) | 2 | 55 `add-session-timers` | Domain | Planned | — |
| 39 | [Timer requirement on negotiated success](../handoff/openspec/specs/sip-invite-extensions/spec.md#L453) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 40 | [Tolerance of omitted refresher in initial success](../handoff/openspec/specs/sip-invite-extensions/spec.md#L462) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 41 | [Success without a negotiated session timer](../handoff/openspec/specs/sip-invite-extensions/spec.md#L471) | 2 | 55 `add-session-timers` | Domain | Planned | — |
| 42 | [Minimum interval rejection](../handoff/openspec/specs/sip-invite-extensions/spec.md#L486) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 43 | [Effective minimum after interval feedback](../handoff/openspec/specs/sip-invite-extensions/spec.md#L496) | 2 | 55 `add-session-timers` | Domain | Planned | — |
| 44 | [Initial INVITE retry after 422](../handoff/openspec/specs/sip-invite-extensions/spec.md#L512) | 2 | 55 `add-session-timers` | Domain | Planned | — |
| 45 | [Scheduled UPDATE retry after 422](../handoff/openspec/specs/sip-invite-extensions/spec.md#L527) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 46 | [Session timer expiration reference](../handoff/openspec/specs/sip-invite-extensions/spec.md#L537) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 47 | [Scheduled refresh timing](../handoff/openspec/specs/sip-invite-extensions/spec.md#L546) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 48 | [Scheduled refresh method and description](../handoff/openspec/specs/sip-invite-extensions/spec.md#L556) | 2 | 55 `add-session-timers` | Domain | Planned | — |
| 49 | [Outgoing refresh timer fields](../handoff/openspec/specs/sip-invite-extensions/spec.md#L572) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 50 | [Missing remote refresh](../handoff/openspec/specs/sip-invite-extensions/spec.md#L581) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 51 | [Terminal scheduled refresh failure](../handoff/openspec/specs/sip-invite-extensions/spec.md#L591) | 2 | 55 `add-session-timers` | Domain | Planned | — |
| 52 | [Timer cancellation and session cleanup](../handoff/openspec/specs/sip-invite-extensions/spec.md#L606) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 53 | [Refresh transaction notifications](../handoff/openspec/specs/sip-invite-extensions/spec.md#L616) | 1 | 55 `add-session-timers` | Domain | Planned | — |
| 54 | [Full SDP interoperability for reliable progress](../handoff/openspec/specs/sip-invite-extensions/spec.md#L625) | 2 | 53 `add-reliable-progress` | External | Planned | — |
| 55 | [Full SDP interoperability for UPDATE](../handoff/openspec/specs/sip-invite-extensions/spec.md#L641) | 1 | 54 `add-update` | External | Planned | — |
| 56 | [Full SDP interoperability for scheduled re-INVITE](../handoff/openspec/specs/sip-invite-extensions/spec.md#L651) | 2 | 59 `add-trickle-info` | External | Planned | — |

## sip-invite-sessions

[handoff/openspec/specs/sip-invite-sessions/spec.md](../handoff/openspec/specs/sip-invite-sessions/spec.md) · [Reuse decisions](stdlib.md#sip-invite-sessions)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Initial client session initiation](../handoff/openspec/specs/sip-invite-sessions/spec.md#L9) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 2 | [Client early progress](../handoff/openspec/specs/sip-invite-sessions/spec.md#L19) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 3 | [Client success confirmation](../handoff/openspec/specs/sip-invite-sessions/spec.md#L29) | 2 | 49 `add-invite-session` | Domain | Planned | — |
| 4 | [Replay of a successful dialog ACK](../handoff/openspec/specs/sip-invite-sessions/spec.md#L45) | 2 | 49 `add-invite-session` | Domain | Planned | — |
| 5 | [Initial client failure outcome](../handoff/openspec/specs/sip-invite-sessions/spec.md#L61) | 2 | 49 `add-invite-session` | Domain | Planned | — |
| 6 | [Initial request verification](../handoff/openspec/specs/sip-invite-sessions/spec.md#L76) | 2 | 49 `add-invite-session` | Domain | Planned | — |
| 7 | [Server session and response preparation](../handoff/openspec/specs/sip-invite-sessions/spec.md#L91) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 8 | [Initial server progress and acceptance](../handoff/openspec/specs/sip-invite-sessions/spec.md#L100) | 3 | 49 `add-invite-session` | Domain | Planned | — |
| 9 | [Server success confirmation](../handoff/openspec/specs/sip-invite-sessions/spec.md#L120) | 3 | 49 `add-invite-session` | Domain | Planned | — |
| 10 | [Server success retransmission](../handoff/openspec/specs/sip-invite-sessions/spec.md#L139) | 2 | 49 `add-invite-session` | Domain | Planned | — |
| 11 | [Server termination after missing success ACK](../handoff/openspec/specs/sip-invite-sessions/spec.md#L154) | 2 | 52 `add-reinvite` | Domain | Planned | — |
| 12 | [Local refusal of an initial invitation](../handoff/openspec/specs/sip-invite-sessions/spec.md#L169) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 13 | [Outgoing initial cancellation gating](../handoff/openspec/specs/sip-invite-sessions/spec.md#L179) | 2 | 50 `add-session-termination` | Domain | Planned | — |
| 14 | [Initial cancellation outcome](../handoff/openspec/specs/sip-invite-sessions/spec.md#L194) | 1 | 50 `add-session-termination` | Domain | Planned | — |
| 15 | [Success racing cancellation](../handoff/openspec/specs/sip-invite-sessions/spec.md#L205) | 1 | 50 `add-session-termination` | Domain | Planned | — |
| 16 | [Local established session end](../handoff/openspec/specs/sip-invite-sessions/spec.md#L215) | 2 | 50 `add-session-termination` | Domain | Planned | — |
| 17 | [Server BYE confirmation gating](../handoff/openspec/specs/sip-invite-sessions/spec.md#L230) | 1 | 50 `add-session-termination` | Domain | Planned | — |
| 18 | [Peer established session end](../handoff/openspec/specs/sip-invite-sessions/spec.md#L240) | 1 | 50 `add-session-termination` | Domain | Planned | — |
| 19 | [Session reference lifetime](../handoff/openspec/specs/sip-invite-sessions/spec.md#L249) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 20 | [Primary session selection across forks](../handoff/openspec/specs/sip-invite-sessions/spec.md#L259) | 1 | 50 `add-session-termination` | Domain | Planned | — |
| 21 | [Independent fork acknowledgment](../handoff/openspec/specs/sip-invite-sessions/spec.md#L269) | 2 | 50 `add-session-termination` | Domain | Planned | — |
| 22 | [Remaining early dialog termination](../handoff/openspec/specs/sip-invite-sessions/spec.md#L284) | 2 | 50 `add-session-termination` | Domain | Planned | — |
| 23 | [Redirect policy entry](../handoff/openspec/specs/sip-invite-sessions/spec.md#L298) | 1 | 51 `add-redirect-policy` | Domain | Planned | — |
| 24 | [Redirect candidate ordering and uniqueness](../handoff/openspec/specs/sip-invite-sessions/spec.md#L308) | 1 | 51 `add-redirect-policy` | Domain | Planned | — |
| 25 | [Following a redirect candidate](../handoff/openspec/specs/sip-invite-sessions/spec.md#L318) | 1 | 51 `add-redirect-policy` | Domain | Planned | — |
| 26 | [Redirect skip, stop and deferral](../handoff/openspec/specs/sip-invite-sessions/spec.md#L328) | 3 | 51 `add-redirect-policy` | Domain | Planned | — |
| 27 | [Redirect attempt completion](../handoff/openspec/specs/sip-invite-sessions/spec.md#L348) | 2 | 51 `add-redirect-policy` | Domain | Planned | — |
| 28 | [Offered INVITE placement](../handoff/openspec/specs/sip-invite-sessions/spec.md#L364) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 29 | [Offerless INVITE placement](../handoff/openspec/specs/sip-invite-sessions/spec.md#L374) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 30 | [Ordinary provisional answer preview](../handoff/openspec/specs/sip-invite-sessions/spec.md#L384) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 31 | [Pending offer isolation](../handoff/openspec/specs/sip-invite-sessions/spec.md#L394) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 32 | [Remote offer and exchange notifications](../handoff/openspec/specs/sip-invite-sessions/spec.md#L403) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 33 | [Unacceptable offer in a successful response](../handoff/openspec/specs/sip-invite-sessions/spec.md#L413) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 34 | [Session body selection](../handoff/openspec/specs/sip-invite-sessions/spec.md#L422) | 1 | 48 `add-session-descriptions` | Domain | Planned | — |
| 35 | [Outgoing mixed session body construction](../handoff/openspec/specs/sip-invite-sessions/spec.md#L431) | 1 | 48 `add-session-descriptions` | Domain | Planned | — |
| 36 | [Session description inspection outcomes](../handoff/openspec/specs/sip-invite-sessions/spec.md#L440) | 1 | 48 `add-session-descriptions` | Domain | Planned | — |
| 37 | [Unsupported required request content](../handoff/openspec/specs/sip-invite-sessions/spec.md#L449) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 38 | [Refusal of a valid unacceptable offer](../handoff/openspec/specs/sip-invite-sessions/spec.md#L459) | 1 | 49 `add-invite-session` | Domain | Planned | — |
| 39 | [Full SDP interoperability with Pion](../handoff/openspec/specs/sip-invite-sessions/spec.md#L469) | 2 | 52 `add-reinvite` | External | Planned | — |
| 40 | [Established session modification](../handoff/openspec/specs/sip-invite-sessions/spec.md#L484) | 1 | 52 `add-reinvite` | Domain | Planned | — |
| 41 | [Application control of an offered incoming modification](../handoff/openspec/specs/sip-invite-sessions/spec.md#L494) | 2 | 52 `add-reinvite` | Domain | Planned | — |
| 42 | [Local offer for an incoming offerless modification](../handoff/openspec/specs/sip-invite-sessions/spec.md#L509) | 1 | 52 `add-reinvite` | Domain | Planned | — |
| 43 | [Established parameters after ordinary failed modification](../handoff/openspec/specs/sip-invite-sessions/spec.md#L518) | 1 | 52 `add-reinvite` | Domain | Planned | — |
| 44 | [Outbound INVITE overlap](../handoff/openspec/specs/sip-invite-sessions/spec.md#L528) | 2 | 52 `add-reinvite` | Domain | Planned | — |
| 45 | [Incoming INVITE overlap](../handoff/openspec/specs/sip-invite-sessions/spec.md#L544) | 1 | 52 `add-reinvite` | Domain | Planned | — |
| 46 | [Retry timing after re-INVITE collision](../handoff/openspec/specs/sip-invite-sessions/spec.md#L554) | 1 | 52 `add-reinvite` | Domain | Planned | — |
| 47 | [Cancel a pending re-INVITE](../handoff/openspec/specs/sip-invite-sessions/spec.md#L563) | 1 | 52 `add-reinvite` | Domain | Planned | — |
| 48 | [Cancel an incoming modification before changes take effect](../handoff/openspec/specs/sip-invite-sessions/spec.md#L573) | 1 | 52 `add-reinvite` | Domain | Planned | — |
| 49 | [Cancellation after executed modification](../handoff/openspec/specs/sip-invite-sessions/spec.md#L583) | 1 | 52 `add-reinvite` | Domain | Planned | — |
| 50 | [Dialog loss on outgoing re-INVITE](../handoff/openspec/specs/sip-invite-sessions/spec.md#L593) | 2 | 52 `add-reinvite` | Domain | Planned | — |

## sip-invite-transactions

[handoff/openspec/specs/sip-invite-transactions/spec.md](../handoff/openspec/specs/sip-invite-transactions/spec.md) · [Reuse decisions](stdlib.md#sip-invite-transactions)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [INVITE client initiation](../handoff/openspec/specs/sip-invite-transactions/spec.md#L9) | 1 | 40 `add-invite-client` | Domain | Planned | — |
| 2 | [INVITE request retransmission](../handoff/openspec/specs/sip-invite-transactions/spec.md#L19) | 1 | 40 `add-invite-client` | Domain | Planned | — |
| 3 | [Client provisional delivery](../handoff/openspec/specs/sip-invite-transactions/spec.md#L30) | 2 | 40 `add-invite-client` | Domain | Planned | — |
| 4 | [Client Calling deadline](../handoff/openspec/specs/sip-invite-transactions/spec.md#L46) | 1 | 40 `add-invite-client` | Domain | Planned | — |
| 5 | [Stop INVITE periodic retransmission](../handoff/openspec/specs/sip-invite-transactions/spec.md#L56) | 1 | 40 `add-invite-client` | Domain | Planned | — |
| 6 | [Additional INVITE client deadline](../handoff/openspec/specs/sip-invite-transactions/spec.md#L66) | 1 | 40 `add-invite-client` | Domain | Planned | — |
| 7 | [Client non-success final delivery](../handoff/openspec/specs/sip-invite-transactions/spec.md#L77) | 1 | 40 `add-invite-client` | Domain | Planned | — |
| 8 | [Transaction ACK transmission](../handoff/openspec/specs/sip-invite-transactions/spec.md#L86) | 2 | 40 `add-invite-client` | Domain | Planned | — |
| 9 | [Derive a non-success transaction ACK](../handoff/openspec/specs/sip-invite-transactions/spec.md#L100) | 1 | 40 `add-invite-client` | Domain | Planned | — |
| 10 | [Wire ACK credentials](../handoff/openspec/specs/sip-invite-transactions/spec.md#L110) | 1 | 40 `add-invite-client` | Domain | Planned | — |
| 11 | [Client failure retention](../handoff/openspec/specs/sip-invite-transactions/spec.md#L120) | 1 | 40 `add-invite-client` | Domain | Planned | — |
| 12 | [Configured INVITE deadline profile](../handoff/openspec/specs/sip-invite-transactions/spec.md#L130) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 13 | [INVITE server initialization](../handoff/openspec/specs/sip-invite-transactions/spec.md#L140) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 14 | [Wire INVITE Trying response](../handoff/openspec/specs/sip-invite-transactions/spec.md#L149) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 15 | [Server provisional delivery and replay](../handoff/openspec/specs/sip-invite-transactions/spec.md#L159) | 2 | 41 `add-invite-server` | Domain | Planned | — |
| 16 | [Server non-success final submission](../handoff/openspec/specs/sip-invite-transactions/spec.md#L174) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 17 | [Server failure retransmission](../handoff/openspec/specs/sip-invite-transactions/spec.md#L184) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 18 | [Non-success acknowledgement matching](../handoff/openspec/specs/sip-invite-transactions/spec.md#L194) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 19 | [Server acknowledgement of a non-success final](../handoff/openspec/specs/sip-invite-transactions/spec.md#L204) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 20 | [Server confirmation retention](../handoff/openspec/specs/sip-invite-transactions/spec.md#L213) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 21 | [Server failure acknowledgement deadline](../handoff/openspec/specs/sip-invite-transactions/spec.md#L223) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 22 | [Successful INVITE client retention](../handoff/openspec/specs/sip-invite-transactions/spec.md#L232) | 2 | 40 `add-invite-client` | Domain | Planned | — |
| 23 | [Successful INVITE server retention](../handoff/openspec/specs/sip-invite-transactions/spec.md#L248) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 24 | [Successful response handoff](../handoff/openspec/specs/sip-invite-transactions/spec.md#L258) | 1 | 41 `add-invite-server` | Domain | Planned | — |
| 25 | [Derive CANCEL from the original INVITE](../handoff/openspec/specs/sip-invite-transactions/spec.md#L269) | 1 | 42 `add-cancel-transaction` | Domain | Planned | — |
| 26 | [Derived request ownership](../handoff/openspec/specs/sip-invite-transactions/spec.md#L279) | 1 | 42 `add-cancel-transaction` | Domain | Planned | — |
| 27 | [CANCEL transport and send timing](../handoff/openspec/specs/sip-invite-transactions/spec.md#L289) | 1 | 42 `add-cancel-transaction` | Domain | Planned | — |
| 28 | [CANCEL association to an INVITE](../handoff/openspec/specs/sip-invite-transactions/spec.md#L299) | 1 | 42 `add-cancel-transaction` | Domain | Planned | — |
| 29 | [CANCEL wire outcomes](../handoff/openspec/specs/sip-invite-transactions/spec.md#L308) | 2 | 42 `add-cancel-transaction` | Domain | Planned | — |
| 30 | [Client waiting for an INVITE final after CANCEL](../handoff/openspec/specs/sip-invite-transactions/spec.md#L324) | 1 | 42 `add-cancel-transaction` | Domain | Planned | — |
| 31 | [CANCEL transaction boundary](../handoff/openspec/specs/sip-invite-transactions/spec.md#L334) | 1 | 42 `add-cancel-transaction` | Domain | Planned | — |

## sip-message-composition

[handoff/openspec/specs/sip-message-composition/spec.md](../handoff/openspec/specs/sip-message-composition/spec.md) · [Reuse decisions](stdlib.md#sip-message-composition)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Composition body media type](../handoff/openspec/specs/sip-message-composition/spec.md#L9) | 1 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 2 | [Composition document format](../handoff/openspec/specs/sip-message-composition/spec.md#L20) | 1 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 3 | [Composition child sequence](../handoff/openspec/specs/sip-message-composition/spec.md#L29) | 1 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 4 | [Composition element names](../handoff/openspec/specs/sip-message-composition/spec.md#L39) | 1 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 5 | [Composition state values](../handoff/openspec/specs/sip-message-composition/spec.md#L48) | 2 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 6 | [Optional last activity time](../handoff/openspec/specs/sip-message-composition/spec.md#L63) | 3 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 7 | [Optional media hint](../handoff/openspec/specs/sip-message-composition/spec.md#L84) | 2 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 8 | [Composition text escaping](../handoff/openspec/specs/sip-message-composition/spec.md#L100) | 1 | 71 `add-composition-bodies` | Direct | Planned | — |
| 9 | [Optional refresh value](../handoff/openspec/specs/sip-message-composition/spec.md#L110) | 4 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 10 | [Composition extension elements](../handoff/openspec/specs/sip-message-composition/spec.md#L136) | 1 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 11 | [Composition parse inputs and requested outputs](../handoff/openspec/specs/sip-message-composition/spec.md#L146) | 1 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 12 | [Composition parse failures](../handoff/openspec/specs/sip-message-composition/spec.md#L157) | 5 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 13 | [Constructed composition result lifetime](../handoff/openspec/specs/sip-message-composition/spec.md#L186) | 2 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 14 | [Composition parse result lifetime](../handoff/openspec/specs/sip-message-composition/spec.md#L200) | 1 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 15 | [Bounded composition body rendering](../handoff/openspec/specs/sip-message-composition/spec.md#L210) | 1 | 71 `add-composition-bodies` | Adapt | Planned | — |
| 16 | [Composition indication operation boundary](../handoff/openspec/specs/sip-message-composition/spec.md#L220) | 1 | 71 `add-composition-bodies` | Application | Planned | — |

## sip-message-envelope

[handoff/openspec/specs/sip-message-envelope/spec.md](../handoff/openspec/specs/sip-message-envelope/spec.md) · [Reuse decisions](stdlib.md#sip-message-envelope)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Encoded envelope layout](../handoff/openspec/specs/sip-message-envelope/spec.md#L9) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 2 | [Request start-line fields](../handoff/openspec/specs/sip-message-envelope/spec.md#L18) | 5 | 10 `add-message-envelope` | Domain | Planned | — |
| 3 | [Method identity](../handoff/openspec/specs/sip-message-envelope/spec.md#L47) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 4 | [Method token lifetime](../handoff/openspec/specs/sip-message-envelope/spec.md#L56) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 5 | [Response start-line fields](../handoff/openspec/specs/sip-message-envelope/spec.md#L66) | 4 | 10 `add-message-envelope` | Domain | Planned | — |
| 6 | [SIP version spelling](../handoff/openspec/specs/sip-message-envelope/spec.md#L91) | 3 | 10 `add-message-envelope` | Domain | Planned | — |
| 7 | [Standalone response status line](../handoff/openspec/specs/sip-message-envelope/spec.md#L110) | 2 | 10 `add-message-envelope` | Domain | Planned | — |
| 8 | [Default reason lookup](../handoff/openspec/specs/sip-message-envelope/spec.md#L124) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 9 | [Generic header rows](../handoff/openspec/specs/sip-message-envelope/spec.md#L133) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 10 | [Header lookup by type](../handoff/openspec/specs/sip-message-envelope/spec.md#L142) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 11 | [Header lookup by name](../handoff/openspec/specs/sip-message-envelope/spec.md#L153) | 3 | 10 `add-message-envelope` | Domain | Planned | — |
| 12 | [Header removal by type](../handoff/openspec/specs/sip-message-envelope/spec.md#L177) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 13 | [Header unfolding](../handoff/openspec/specs/sip-message-envelope/spec.md#L188) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 14 | [Recoverable header parse error](../handoff/openspec/specs/sip-message-envelope/spec.md#L197) | 2 | 13 `add-entity-fields` | Domain | Planned | — |
| 15 | [Fatal start-line parse error](../handoff/openspec/specs/sip-message-envelope/spec.md#L212) | 2 | 10 `add-message-envelope` | Domain | Planned | — |
| 16 | [Structural message parse](../handoff/openspec/specs/sip-message-envelope/spec.md#L228) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 17 | [Standalone header value parsing](../handoff/openspec/specs/sip-message-envelope/spec.md#L237) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 18 | [Standalone header list recovery](../handoff/openspec/specs/sip-message-envelope/spec.md#L247) | 2 | 13 `add-entity-fields` | Domain | Planned | — |
| 19 | [Standalone header list separators](../handoff/openspec/specs/sip-message-envelope/spec.md#L261) | 2 | 13 `add-entity-fields` | Domain | Planned | — |
| 20 | [Counted parser input and result lifetime](../handoff/openspec/specs/sip-message-envelope/spec.md#L275) | 1 | 10 `add-message-envelope` | Adapt | Planned | — |
| 21 | [Counted body content](../handoff/openspec/specs/sip-message-envelope/spec.md#L284) | 3 | 10 `add-message-envelope` | Adapt | Planned | — |
| 22 | [Empty parsed body](../handoff/openspec/specs/sip-message-envelope/spec.md#L304) | 1 | 10 `add-message-envelope` | Adapt | Planned | — |
| 23 | [Created counted body](../handoff/openspec/specs/sip-message-envelope/spec.md#L313) | 2 | 10 `add-message-envelope` | Adapt | Planned | — |
| 24 | [Independent message copy](../handoff/openspec/specs/sip-message-envelope/spec.md#L327) | 1 | 10 `add-message-envelope` | Adapt | Planned | — |
| 25 | [Independent generic body copy](../handoff/openspec/specs/sip-message-envelope/spec.md#L337) | 1 | 10 `add-message-envelope` | Adapt | Planned | — |
| 26 | [Application body copy](../handoff/openspec/specs/sip-message-envelope/spec.md#L347) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 27 | [Content length on the wire](../handoff/openspec/specs/sip-message-envelope/spec.md#L357) | 2 | 11 `add-sip-framing` | Domain | Planned | — |
| 28 | [Content type on the wire](../handoff/openspec/specs/sip-message-envelope/spec.md#L371) | 1 | 11 `add-sip-framing` | Domain | Planned | — |
| 29 | [Stream boundary discovery](../handoff/openspec/specs/sip-message-envelope/spec.md#L380) | 3 | 11 `add-sip-framing` | Domain | Planned | — |
| 30 | [Incomplete stream prefix](../handoff/openspec/specs/sip-message-envelope/spec.md#L402) | 3 | 11 `add-sip-framing` | Domain | Planned | — |
| 31 | [Missing stream content length](../handoff/openspec/specs/sip-message-envelope/spec.md#L421) | 1 | 11 `add-sip-framing` | Domain | Planned | — |
| 32 | [Invalid stream content length](../handoff/openspec/specs/sip-message-envelope/spec.md#L430) | 1 | 11 `add-sip-framing` | Domain | Planned | — |
| 33 | [Datagram boundary discovery](../handoff/openspec/specs/sip-message-envelope/spec.md#L439) | 1 | 11 `add-sip-framing` | Domain | Planned | — |
| 34 | [Datagram wire body extent](../handoff/openspec/specs/sip-message-envelope/spec.md#L448) | 3 | 11 `add-sip-framing` | Domain | Planned | — |
| 35 | [Bounded envelope writing](../handoff/openspec/specs/sip-message-envelope/spec.md#L468) | 3 | 10 `add-message-envelope` | Domain | Planned | — |
| 36 | [Explicit entity metadata](../handoff/openspec/specs/sip-message-envelope/spec.md#L494) | 1 | 10 `add-message-envelope` | Domain | Planned | — |
| 37 | [Application body writer](../handoff/openspec/specs/sip-message-envelope/spec.md#L505) | 2 | 10 `add-message-envelope` | Domain | Planned | — |
| 38 | [Insufficient write capacity](../handoff/openspec/specs/sip-message-envelope/spec.md#L519) | 2 | 10 `add-message-envelope` | Domain | Planned | — |

## sip-message-requests

[handoff/openspec/specs/sip-message-requests/spec.md](../handoff/openspec/specs/sip-message-requests/spec.md) · [Reuse decisions](stdlib.md#sip-message-requests)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Independent MESSAGE preparation and submission](../handoff/openspec/specs/sip-message-requests/spec.md#L9) | 1 | 72 `add-message-exchanges` | Domain | Planned | — |
| 2 | [MESSAGE request Contact](../handoff/openspec/specs/sip-message-requests/spec.md#L19) | 1 | 72 `add-message-exchanges` | Domain | Planned | — |
| 3 | [MESSAGE dialog association](../handoff/openspec/specs/sip-message-requests/spec.md#L28) | 2 | 72 `add-message-exchanges` | Domain | Planned | — |
| 4 | [MESSAGE body carriage](../handoff/openspec/specs/sip-message-requests/spec.md#L43) | 4 | 72 `add-message-exchanges` | Domain | Planned | — |
| 5 | [Application MESSAGE handling](../handoff/openspec/specs/sip-message-requests/spec.md#L68) | 2 | 72 `add-message-exchanges` | Domain | Planned | — |
| 6 | [Application response for unsupported media](../handoff/openspec/specs/sip-message-requests/spec.md#L83) | 1 | 72 `add-message-exchanges` | Domain | Planned | — |
| 7 | [Successful MESSAGE response metadata](../handoff/openspec/specs/sip-message-requests/spec.md#L93) | 1 | 72 `add-message-exchanges` | Domain | Planned | — |
| 8 | [MESSAGE retransmission handling](../handoff/openspec/specs/sip-message-requests/spec.md#L102) | 1 | 72 `add-message-exchanges` | Domain | Planned | — |
| 9 | [MESSAGE capability advertisement](../handoff/openspec/specs/sip-message-requests/spec.md#L111) | 1 | 72 `add-message-exchanges` | Domain | Planned | — |
| 10 | [Core-only MESSAGE profile](../handoff/openspec/specs/sip-message-requests/spec.md#L120) | 1 | 72 `add-message-exchanges` | Domain | Planned | — |
| 11 | [MESSAGE client outcomes](../handoff/openspec/specs/sip-message-requests/spec.md#L130) | 2 | 72 `add-message-exchanges` | Domain | Planned | — |
| 12 | [MESSAGE delivery status interpretation](../handoff/openspec/specs/sip-message-requests/spec.md#L146) | 1 | 72 `add-message-exchanges` | Application | Planned | — |
| 13 | [MESSAGE validity headers](../handoff/openspec/specs/sip-message-requests/spec.md#L156) | 1 | 72 `add-message-exchanges` | Adapt | Planned | — |
| 14 | [Application interpretation of MESSAGE expiry](../handoff/openspec/specs/sip-message-requests/spec.md#L165) | 3 | 72 `add-message-exchanges` | Application | Planned | — |
| 15 | [Application control of pending MESSAGE transactions](../handoff/openspec/specs/sip-message-requests/spec.md#L184) | 2 | 72 `add-message-exchanges` | Application | Planned | — |
| 16 | [Application control of MESSAGE request size](../handoff/openspec/specs/sip-message-requests/spec.md#L200) | 3 | 72 `add-message-exchanges` | Application | Planned | — |
| 17 | [Composition status rejection](../handoff/openspec/specs/sip-message-requests/spec.md#L222) | 1 | 72 `add-message-exchanges` | Application | Planned | — |

## sip-message-waiting

[handoff/openspec/specs/sip-message-waiting/spec.md](../handoff/openspec/specs/sip-message-waiting/spec.md) · [Reuse decisions](stdlib.md#sip-message-waiting)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Message waiting package registration](../handoff/openspec/specs/sip-message-waiting/spec.md#L9) | 1 | 70 `add-message-waiting` | Domain | Planned | — |
| 2 | [Initial subscriber request](../handoff/openspec/specs/sip-message-waiting/spec.md#L19) | 2 | 70 `add-message-waiting` | Domain | Planned | — |
| 3 | [Subscriber renewal and zero expiry](../handoff/openspec/specs/sip-message-waiting/spec.md#L35) | 2 | 70 `add-message-waiting` | Domain | Planned | — |
| 4 | [Raw notification delivery](../handoff/openspec/specs/sip-message-waiting/spec.md#L51) | 4 | 70 `add-message-waiting` | Domain | Planned | — |
| 5 | [Subscriber response disposition](../handoff/openspec/specs/sip-message-waiting/spec.md#L75) | 2 | 70 `add-message-waiting` | Domain | Planned | — |
| 6 | [Out-of-dialog unsolicited notification](../handoff/openspec/specs/sip-message-waiting/spec.md#L90) | 1 | 70 `add-message-waiting` | Domain | Planned | — |
| 7 | [Notifier media offer](../handoff/openspec/specs/sip-message-waiting/spec.md#L100) | 3 | 70 `add-message-waiting` | Domain | Planned | — |
| 8 | [Notifier expiry selection](../handoff/openspec/specs/sip-message-waiting/spec.md#L120) | 1 | 70 `add-message-waiting` | Domain | Planned | — |
| 9 | [Initial positive synchronization](../handoff/openspec/specs/sip-message-waiting/spec.md#L129) | 1 | 70 `add-message-waiting` | Domain | Planned | — |
| 10 | [Explicit notification preparation](../handoff/openspec/specs/sip-message-waiting/spec.md#L140) | 1 | 70 `add-message-waiting` | Domain | Planned | — |
| 11 | [Application-selected notification media type](../handoff/openspec/specs/sip-message-waiting/spec.md#L150) | 1 | 70 `add-message-waiting` | Domain | Planned | — |
| 12 | [Remembered notification content](../handoff/openspec/specs/sip-message-waiting/spec.md#L160) | 2 | 70 `add-message-waiting` | Domain | Planned | — |
| 13 | [Notification submission and retirement](../handoff/openspec/specs/sip-message-waiting/spec.md#L177) | 2 | 70 `add-message-waiting` | Domain | Planned | — |
| 14 | [Positive refresh confirmation](../handoff/openspec/specs/sip-message-waiting/spec.md#L194) | 2 | 70 `add-message-waiting` | Domain | Planned | — |
| 15 | [Default terminal notification](../handoff/openspec/specs/sip-message-waiting/spec.md#L209) | 2 | 70 `add-message-waiting` | Domain | Planned | — |
| 16 | [Application-owned terminal notification](../handoff/openspec/specs/sip-message-waiting/spec.md#L225) | 1 | 70 `add-message-waiting` | Domain | Planned | — |
| 17 | [Local termination](../handoff/openspec/specs/sip-message-waiting/spec.md#L235) | 1 | 70 `add-message-waiting` | Domain | Planned | — |
| 18 | [Message-summary format responsibility](../handoff/openspec/specs/sip-message-waiting/spec.md#L244) | 2 | 70 `add-message-waiting` | Application | Planned | — |
| 19 | [Optional per-message headers](../handoff/openspec/specs/sip-message-waiting/spec.md#L260) | 2 | 70 `add-message-waiting` | Application | Planned | — |
| 20 | [Mailbox policy boundary](../handoff/openspec/specs/sip-message-waiting/spec.md#L276) | 1 | 70 `add-message-waiting` | Application | Planned | — |
| 21 | [Message-summary eligibility before default reuse](../handoff/openspec/specs/sip-message-waiting/spec.md#L285) | 2 | 70 `add-message-waiting` | Application | Planned | — |

## sip-multipart

[handoff/openspec/specs/sip-multipart/spec.md](../handoff/openspec/specs/sip-multipart/spec.md) · [Reuse decisions](stdlib.md#sip-multipart)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Declared MIME boundary](../handoff/openspec/specs/sip-multipart/spec.md#L9) | 1 | 14 `add-multipart-bodies` | Adapt | Planned | — |
| 2 | [Complete multipart wire framing](../handoff/openspec/specs/sip-multipart/spec.md#L20) | 1 | 14 `add-multipart-bodies` | Adapt | Planned | — |
| 3 | [Delimiter recognition at line start](../handoff/openspec/specs/sip-multipart/spec.md#L29) | 1 | 14 `add-multipart-bodies` | Adapt | Planned | — |
| 4 | [Enclosing delimiter integrity](../handoff/openspec/specs/sip-multipart/spec.md#L39) | 1 | 14 `add-multipart-bodies` | Adapt | Planned | — |
| 5 | [Effective part media type](../handoff/openspec/specs/sip-multipart/spec.md#L49) | 2 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 6 | [Counted multipart parse](../handoff/openspec/specs/sip-multipart/spec.md#L65) | 3 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 7 | [Received multipart media descriptor](../handoff/openspec/specs/sip-multipart/spec.md#L87) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 8 | [Parse with no matching delimiter](../handoff/openspec/specs/sip-multipart/spec.md#L97) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 9 | [Received part order](../handoff/openspec/specs/sip-multipart/spec.md#L107) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 10 | [Received part headers](../handoff/openspec/specs/sip-multipart/spec.md#L117) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 11 | [Opaque part payload](../handoff/openspec/specs/sip-multipart/spec.md#L128) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 12 | [Part transfer encoding metadata](../handoff/openspec/specs/sip-multipart/spec.md#L138) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 13 | [Received raw body span](../handoff/openspec/specs/sip-multipart/spec.md#L148) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 14 | [Received boundary access](../handoff/openspec/specs/sip-multipart/spec.md#L159) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 15 | [Multipart representation in received SIP](../handoff/openspec/specs/sip-multipart/spec.md#L169) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 16 | [Default multipart construction](../handoff/openspec/specs/sip-multipart/spec.md#L181) | 2 | 14 `add-multipart-bodies` | Adapt | Planned | — |
| 17 | [Supplied multipart construction metadata](../handoff/openspec/specs/sip-multipart/spec.md#L196) | 1 | 14 `add-multipart-bodies` | Adapt | Planned | — |
| 18 | [Raw access on a created multipart body](../handoff/openspec/specs/sip-multipart/spec.md#L206) | 1 | 14 `add-multipart-bodies` | Adapt | Planned | — |
| 19 | [Multipart append order and iteration](../handoff/openspec/specs/sip-multipart/spec.md#L215) | 2 | 14 `add-multipart-bodies` | Adapt | Planned | — |
| 20 | [Multipart part preparation](../handoff/openspec/specs/sip-multipart/spec.md#L230) | 2 | 14 `add-multipart-bodies` | Adapt | Planned | — |
| 21 | [Multipart lookup by media type](../handoff/openspec/specs/sip-multipart/spec.md#L246) | 3 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 22 | [Multipart lookup by header](../handoff/openspec/specs/sip-multipart/spec.md#L267) | 2 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 23 | [Multipart lookup by Content-ID](../handoff/openspec/specs/sip-multipart/spec.md#L283) | 3 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 24 | [Counted standalone multipart output](../handoff/openspec/specs/sip-multipart/spec.md#L305) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 25 | [Multipart output capacity failure](../handoff/openspec/specs/sip-multipart/spec.md#L317) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 26 | [Empty multipart output failure](../handoff/openspec/specs/sip-multipart/spec.md#L328) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 27 | [Attached part writer failure](../handoff/openspec/specs/sip-multipart/spec.md#L337) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 28 | [Generated part metadata on output](../handoff/openspec/specs/sip-multipart/spec.md#L347) | 2 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 29 | [Explicit part metadata on output](../handoff/openspec/specs/sip-multipart/spec.md#L364) | 2 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 30 | [Untyped part metadata on output](../handoff/openspec/specs/sip-multipart/spec.md#L380) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 31 | [Multipart output in a SIP envelope](../handoff/openspec/specs/sip-multipart/spec.md#L390) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 32 | [Independent multipart part copy](../handoff/openspec/specs/sip-multipart/spec.md#L402) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 33 | [Independent multipart container copy](../handoff/openspec/specs/sip-multipart/spec.md#L415) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 34 | [Nested multipart part representation](../handoff/openspec/specs/sip-multipart/spec.md#L425) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |
| 35 | [Received empty typed part](../handoff/openspec/specs/sip-multipart/spec.md#L435) | 1 | 14 `add-multipart-bodies` | Domain | Planned | — |

## sip-nat-integration

[handoff/openspec/specs/sip-nat-integration/spec.md](../handoff/openspec/specs/sip-nat-integration/spec.md) · [Reuse decisions](stdlib.md#sip-nat-integration)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [External UDP publication](../handoff/openspec/specs/sip-nat-integration/spec.md#L9) | 1 | 56 `add-nat-publication` | Domain | Planned | — |
| 2 | [Independent Contact selection](../handoff/openspec/specs/sip-nat-integration/spec.md#L20) | 1 | 56 `add-nat-publication` | Domain | Planned | — |
| 3 | [Publication replacement on retained UDP restart](../handoff/openspec/specs/sip-nat-integration/spec.md#L29) | 1 | 56 `add-nat-publication` | Domain | Planned | — |
| 4 | [Registration mapping observations](../handoff/openspec/specs/sip-nat-integration/spec.md#L40) | 1 | 56 `add-nat-publication` | Domain | Planned | — |
| 5 | [Symmetric responses with an independent publication](../handoff/openspec/specs/sip-nat-integration/spec.md#L50) | 1 | 56 `add-nat-publication` | Domain | Planned | — |
| 6 | [Full ICE SDP interoperability](../handoff/openspec/specs/sip-nat-integration/spec.md#L61) | 2 | 57 `add-ice-descriptions` | External | Planned | — |
| 7 | [ICE credential scope in full SDP](../handoff/openspec/specs/sip-nat-integration/spec.md#L77) | 1 | 57 `add-ice-descriptions` | Domain | Planned | — |
| 8 | [ICE fallback in the media profile](../handoff/openspec/specs/sip-nat-integration/spec.md#L87) | 1 | 57 `add-ice-descriptions` | Domain | Planned | — |
| 9 | [ICE generation change in full SDP](../handoff/openspec/specs/sip-nat-integration/spec.md#L96) | 1 | 57 `add-ice-descriptions` | Domain | Planned | — |
| 10 | [Local Trickle ICE controls](../handoff/openspec/specs/sip-nat-integration/spec.md#L105) | 1 | 58 `add-trickle-negotiation` | Domain | Planned | — |
| 11 | [Incoming required Trickle ICE option](../handoff/openspec/specs/sip-nat-integration/spec.md#L115) | 1 | 58 `add-trickle-negotiation` | Domain | Planned | — |
| 12 | [Trickle ICE SIP capability advertisement](../handoff/openspec/specs/sip-nat-integration/spec.md#L124) | 1 | 58 `add-trickle-negotiation` | Domain | Planned | — |
| 13 | [Trickle ICE initial full description](../handoff/openspec/specs/sip-nat-integration/spec.md#L133) | 1 | 58 `add-trickle-negotiation` | Domain | Planned | — |
| 14 | [Directional package willingness](../handoff/openspec/specs/sip-nat-integration/spec.md#L143) | 2 | 58 `add-trickle-negotiation` | Domain | Planned | — |
| 15 | [Recv-Info response consistency](../handoff/openspec/specs/sip-nat-integration/spec.md#L158) | 2 | 58 `add-trickle-negotiation` | Domain | Planned | — |
| 16 | [Trickle INFO dialog eligibility](../handoff/openspec/specs/sip-nat-integration/spec.md#L172) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 17 | [Early dialog with reliable provisional SDP](../handoff/openspec/specs/sip-nat-integration/spec.md#L181) | 2 | 59 `add-trickle-info` | Domain | Planned | — |
| 18 | [Early dialog with unreliable provisional signaling](../handoff/openspec/specs/sip-nat-integration/spec.md#L198) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 19 | [Early Trickle ICE before an SDP answer](../handoff/openspec/specs/sip-nat-integration/spec.md#L209) | 2 | 59 `add-trickle-info` | Domain | Planned | — |
| 20 | [Repeated unreliable provisional answer](../handoff/openspec/specs/sip-nat-integration/spec.md#L228) | 2 | 59 `add-trickle-info` | Domain | Planned | — |
| 21 | [Application-driven INFO carriage](../handoff/openspec/specs/sip-nat-integration/spec.md#L244) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 22 | [Trickle ICE package envelope](../handoff/openspec/specs/sip-nat-integration/spec.md#L255) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 23 | [Trickle ICE INFO response](../handoff/openspec/specs/sip-nat-integration/spec.md#L265) | 3 | 59 `add-trickle-info` | Domain | Planned | — |
| 24 | [INFO transaction replay](../handoff/openspec/specs/sip-nat-integration/spec.md#L285) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 25 | [Trickle ICE fragment syntax and media selection](../handoff/openspec/specs/sip-nat-integration/spec.md#L295) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 26 | [Pseudo media defaults and extension tolerance](../handoff/openspec/specs/sip-nat-integration/spec.md#L306) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 27 | [Trickle ICE fragment generation validation](../handoff/openspec/specs/sip-nat-integration/spec.md#L317) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 28 | [Cumulative candidate ordering](../handoff/openspec/specs/sip-nat-integration/spec.md#L326) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 29 | [End of candidate signaling](../handoff/openspec/specs/sip-nat-integration/spec.md#L336) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 30 | [Trickle INFO transaction concurrency](../handoff/openspec/specs/sip-nat-integration/spec.md#L346) | 1 | 59 `add-trickle-info` | Domain | Planned | — |
| 31 | [Subsequent SDP during trickling](../handoff/openspec/specs/sip-nat-integration/spec.md#L356) | 1 | 59 `add-trickle-info` | Domain | Planned | — |

## sip-non-invite-transactions

[handoff/openspec/specs/sip-non-invite-transactions/spec.md](../handoff/openspec/specs/sip-non-invite-transactions/spec.md) · [Reuse decisions](stdlib.md#sip-non-invite-transactions)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Transaction service lifecycle](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L9) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 2 | [Direct client transaction creation](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L19) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 3 | [Direct server transaction initialization](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L30) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 4 | [Wire transaction matching](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L41) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 5 | [Unmatched message disposition](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L51) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 6 | [Opaque transaction lookup](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L62) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 7 | [Lookup ownership and retirement](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L72) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 8 | [Caller-supplied transaction lifetime](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L83) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 9 | [Merged request query](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L94) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 10 | [Synchronous local termination](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L104) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 11 | [Delayed local termination](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L114) | 1 | 33 `add-transaction-index` | Domain | Planned | — |
| 12 | [Direct client send state](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L126) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 13 | [Unreliable client retransmissions](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L136) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 14 | [Reliable client sends before a final response](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L147) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 15 | [Client provisional callback ordering](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L157) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 16 | [Client final response processing](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L167) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 17 | [Client response suppression after completion](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L177) | 2 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 18 | [Client completion retention](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L194) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 19 | [Client deadline and local timeout outcome](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L206) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 20 | [Client retransmission limit](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L217) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 21 | [Transaction timer profiles](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L228) | 2 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 22 | [Server duplicate handling before replies](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L244) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 23 | [Server provisional sends and replay](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L254) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 24 | [Server final sends and replay](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L265) | 2 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 25 | [Server response transmission cadence](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L281) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 26 | [Server completion retention](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L292) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 27 | [Stateful send reference ownership](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L304) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 28 | [Wire provisional restrictions](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L314) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 29 | [Wire timeout restriction](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L324) | 1 | 34 `add-non-invite-transactions` | Domain | Planned | — |
| 30 | [Composite server response construction](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L333) | 1 | 35 `add-stateful-requests` | Domain | Planned | — |
| 31 | [Composite response handle ownership](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L344) | 1 | 35 `add-stateful-requests` | Domain | Planned | — |
| 32 | [Convenience request completion](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L354) | 1 | 35 `add-stateful-requests` | Domain | Planned | — |
| 33 | [Alternate destination after server failure](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L364) | 1 | 35 `add-stateful-requests` | Domain | Planned | — |
| 34 | [Alternate eligibility on timeout](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L375) | 1 | 35 `add-stateful-requests` | Domain | Planned | — |
| 35 | [Suppressed convenience failover](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L386) | 1 | 35 `add-stateful-requests` | Domain | Planned | — |
| 36 | [Opt-in pending transport report](../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L396) | 1 | 35 `add-stateful-requests` | Domain | Planned | — |

## sip-presence

[handoff/openspec/specs/sip-presence/spec.md](../handoff/openspec/specs/sip-presence/spec.md) · [Reuse decisions](stdlib.md#sip-presence)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Presence package registration](../handoff/openspec/specs/sip-presence/spec.md#L9) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 2 | [Presence subscriber creation](../handoff/openspec/specs/sip-presence/spec.md#L17) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 3 | [Presence subscription request preparation](../handoff/openspec/specs/sip-presence/spec.md#L26) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 4 | [Presence default duration](../handoff/openspec/specs/sip-presence/spec.md#L34) | 2 | 68 `add-presence-package` | Domain | Planned | — |
| 5 | [Presence notifier creation](../handoff/openspec/specs/sip-presence/spec.md#L47) | 2 | 68 `add-presence-package` | Domain | Planned | — |
| 6 | [Presence initial acceptance](../handoff/openspec/specs/sip-presence/spec.md#L61) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 7 | [Presence notification media candidates](../handoff/openspec/specs/sip-presence/spec.md#L70) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 8 | [Presence media preference weights](../handoff/openspec/specs/sip-presence/spec.md#L78) | 3 | 68 `add-presence-package` | Domain | Planned | — |
| 9 | [Incompatible presence media offer](../handoff/openspec/specs/sip-presence/spec.md#L94) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 10 | [Latest accepted presence media offer](../handoff/openspec/specs/sip-presence/spec.md#L102) | 3 | 68 `add-presence-package` | Domain | Planned | — |
| 11 | [Notifier status updates](../handoff/openspec/specs/sip-presence/spec.md#L121) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 12 | [Notifier tuple identity on update](../handoff/openspec/specs/sip-presence/spec.md#L130) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 13 | [Presence NOTIFY body preparation](../handoff/openspec/specs/sip-presence/spec.md#L138) | 2 | 68 `add-presence-package` | Domain | Planned | — |
| 14 | [Default presence subscriber renewal](../handoff/openspec/specs/sip-presence/spec.md#L153) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 15 | [Default presence notifier actions](../handoff/openspec/specs/sip-presence/spec.md#L161) | 3 | 68 `add-presence-package` | Domain | Planned | — |
| 16 | [Direct presence notification media](../handoff/openspec/specs/sip-presence/spec.md#L177) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 17 | [Presence multipart selection](../handoff/openspec/specs/sip-presence/spec.md#L185) | 2 | 68 `add-presence-package` | Domain | Planned | — |
| 18 | [Unusable notification content](../handoff/openspec/specs/sip-presence/spec.md#L197) | 2 | 68 `add-presence-package` | Domain | Planned | — |
| 19 | [Candidate presence visibility](../handoff/openspec/specs/sip-presence/spec.md#L211) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 20 | [Commit full presence on acceptance](../handoff/openspec/specs/sip-presence/spec.md#L220) | 2 | 68 `add-presence-package` | Domain | Planned | — |
| 21 | [Bodyless notification retains full presence](../handoff/openspec/specs/sip-presence/spec.md#L235) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 22 | [Presence snapshot lifetime](../handoff/openspec/specs/sip-presence/spec.md#L245) | 1 | 68 `add-presence-package` | Domain | Planned | — |
| 23 | [PIDF root and namespaces](../handoff/openspec/specs/sip-presence/spec.md#L253) | 2 | 66 `add-presence-documents` | Adapt | Planned | — |
| 24 | [PIDF wire element order](../handoff/openspec/specs/sip-presence/spec.md#L265) | 2 | 66 `add-presence-documents` | Adapt | Planned | — |
| 25 | [PIDF contact, note and timestamp semantics](../handoff/openspec/specs/sip-presence/spec.md#L278) | 1 | 66 `add-presence-documents` | Adapt | Planned | — |
| 26 | [PIDF raw tuple operations](../handoff/openspec/specs/sip-presence/spec.md#L286) | 1 | 66 `add-presence-documents` | Adapt | Planned | — |
| 27 | [PIDF raw field operations](../handoff/openspec/specs/sip-presence/spec.md#L296) | 1 | 66 `add-presence-documents` | Adapt | Planned | — |
| 28 | [Standalone presence XML operations](../handoff/openspec/specs/sip-presence/spec.md#L305) | 1 | 66 `add-presence-documents` | Adapt | Planned | — |
| 29 | [Presence document copying and borrowed timestamp](../handoff/openspec/specs/sip-presence/spec.md#L314) | 1 | 66 `add-presence-documents` | Adapt | Planned | — |
| 30 | [Full PIDF from typed status](../handoff/openspec/specs/sip-presence/spec.md#L323) | 1 | 66 `add-presence-documents` | Domain | Planned | — |
| 31 | [PIDF typed tuple projection](../handoff/openspec/specs/sip-presence/spec.md#L332) | 1 | 66 `add-presence-documents` | Domain | Planned | — |
| 32 | [Standalone presence decoding result ownership](../handoff/openspec/specs/sip-presence/spec.md#L341) | 1 | 66 `add-presence-documents` | Domain | Planned | — |
| 33 | [PIDF parse failure](../handoff/openspec/specs/sip-presence/spec.md#L349) | 1 | 66 `add-presence-documents` | Domain | Planned | — |
| 34 | [XPIDF document profile](../handoff/openspec/specs/sip-presence/spec.md#L357) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 35 | [XPIDF document editing](../handoff/openspec/specs/sip-presence/spec.md#L365) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 36 | [XPIDF body generation from typed status](../handoff/openspec/specs/sip-presence/spec.md#L373) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 37 | [XPIDF typed projection](../handoff/openspec/specs/sip-presence/spec.md#L381) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 38 | [XPIDF parse errors](../handoff/openspec/specs/sip-presence/spec.md#L389) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 39 | [RPID typed person vocabulary](../handoff/openspec/specs/sip-presence/spec.md#L397) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 40 | [RPID person creation from optional values](../handoff/openspec/specs/sip-presence/spec.md#L405) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 41 | [Repeated raw person additions](../handoff/openspec/specs/sip-presence/spec.md#L413) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 42 | [RPID notes in generated PIDF](../handoff/openspec/specs/sip-presence/spec.md#L421) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 43 | [Typed presence note text](../handoff/openspec/specs/sip-presence/spec.md#L430) | 1 | 67 `add-presence-profiles` | Adapt | Planned | — |
| 44 | [Direct RPID extraction](../handoff/openspec/specs/sip-presence/spec.md#L438) | 2 | 67 `add-presence-profiles` | Domain | Planned | — |
| 45 | [Direct rich note precedence](../handoff/openspec/specs/sip-presence/spec.md#L450) | 2 | 67 `add-presence-profiles` | Domain | Planned | — |
| 46 | [RPID projection on typed tuple status](../handoff/openspec/specs/sip-presence/spec.md#L463) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 47 | [Raw rich metadata access](../handoff/openspec/specs/sip-presence/spec.md#L471) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 48 | [Independent rich records](../handoff/openspec/specs/sip-presence/spec.md#L479) | 1 | 67 `add-presence-profiles` | Domain | Planned | — |
| 49 | [Automatic PIDF tuple timestamps](../handoff/openspec/specs/sip-presence/spec.md#L487) | 2 | 66 `add-presence-documents` | Adapt | Planned | — |
| 50 | [Full PIDF publication content](../handoff/openspec/specs/sip-presence/spec.md#L499) | 1 | 66 `add-presence-documents` | Domain | Planned | — |
| 51 | [Tuple identity in a full publication replacement](../handoff/openspec/specs/sip-presence/spec.md#L508) | 1 | 66 `add-presence-documents` | Domain | Planned | — |

## sip-registration

[handoff/openspec/specs/sip-registration/spec.md](../handoff/openspec/specs/sip-registration/spec.md) · [Reuse decisions](stdlib.md#sip-registration)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Registration initialization and identity](../handoff/openspec/specs/sip-registration/spec.md#L9) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 2 | [Registration URI errors](../handoff/openspec/specs/sip-registration/spec.md#L18) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 3 | [REGISTER protocol addressing](../handoff/openspec/specs/sip-registration/spec.md#L26) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 4 | [Prepared registration ownership](../handoff/openspec/specs/sip-registration/spec.md#L35) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 5 | [Registration wire sequencing](../handoff/openspec/specs/sip-registration/spec.md#L44) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 6 | [Registration Contact and requested expiration](../handoff/openspec/specs/sip-registration/spec.md#L54) | 2 | 46 `add-registration-client` | Domain | Planned | — |
| 7 | [Contact-free registration query](../handoff/openspec/specs/sip-registration/spec.md#L68) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 8 | [Contact replacement with removals](../handoff/openspec/specs/sip-registration/spec.md#L76) | 2 | 46 `add-registration-client` | Domain | Planned | — |
| 9 | [Targeted binding removal](../handoff/openspec/specs/sip-registration/spec.md#L90) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 10 | [All-bindings removal](../handoff/openspec/specs/sip-registration/spec.md#L99) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 11 | [Registration route and additional header configuration](../handoff/openspec/specs/sip-registration/spec.md#L108) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 12 | [Registration submission while busy](../handoff/openspec/specs/sip-registration/spec.md#L118) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 13 | [Registration send reference ownership](../handoff/openspec/specs/sip-registration/spec.md#L128) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 14 | [Registration completion result](../handoff/openspec/specs/sip-registration/spec.md#L137) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 15 | [Registration final response observation](../handoff/openspec/specs/sip-registration/spec.md#L147) | 2 | 46 `add-registration-client` | Domain | Planned | — |
| 16 | [Registration authentication retry](../handoff/openspec/specs/sip-registration/spec.md#L159) | 2 | 46 `add-registration-client` | Domain | Planned | — |
| 17 | [Registration interval correction](../handoff/openspec/specs/sip-registration/spec.md#L173) | 2 | 46 `add-registration-client` | Domain | Planned | — |
| 18 | [Interval correction without higher minimum](../handoff/openspec/specs/sip-registration/spec.md#L188) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 19 | [Registration timeout without a response](../handoff/openspec/specs/sip-registration/spec.md#L197) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 20 | [Registration resolution failure](../handoff/openspec/specs/sip-registration/spec.md#L206) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 21 | [Registration request reservation](../handoff/openspec/specs/sip-registration/spec.md#L216) | 2 | 46 `add-registration-client` | Domain | Planned | — |
| 22 | [Latest registration result](../handoff/openspec/specs/sip-registration/spec.md#L230) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 23 | [Registration destruction during a pending send](../handoff/openspec/specs/sip-registration/spec.md#L240) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 24 | [Reserved request after client destruction](../handoff/openspec/specs/sip-registration/spec.md#L250) | 1 | 46 `add-registration-client` | Domain | Planned | — |
| 25 | [Matched response Contact expiration](../handoff/openspec/specs/sip-registration/spec.md#L260) | 2 | 47 `add-registration-refresh` | Domain | Planned | — |
| 26 | [Binding confirmation boundaries](../handoff/openspec/specs/sip-registration/spec.md#L274) | 1 | 47 `add-registration-refresh` | Domain | Planned | — |
| 27 | [Scalar registration interval](../handoff/openspec/specs/sip-registration/spec.md#L282) | 1 | 47 `add-registration-refresh` | Domain | Planned | — |
| 28 | [Optional registration Contact marker](../handoff/openspec/specs/sip-registration/spec.md#L291) | 1 | 47 `add-registration-refresh` | Domain | Planned | — |
| 29 | [Automatic registration refresh](../handoff/openspec/specs/sip-registration/spec.md#L300) | 2 | 47 `add-registration-refresh` | Domain | Planned | — |
| 30 | [Refresh lead reporting](../handoff/openspec/specs/sip-registration/spec.md#L316) | 1 | 47 `add-registration-refresh` | Domain | Planned | — |
| 31 | [Refresh cancellation after deregistration](../handoff/openspec/specs/sip-registration/spec.md#L324) | 1 | 47 `add-registration-refresh` | Domain | Planned | — |
| 32 | [Registration UDP transport binding](../handoff/openspec/specs/sip-registration/spec.md#L333) | 1 | 47 `add-registration-refresh` | Domain | Planned | — |
| 33 | [Registration Via sent-by override](../handoff/openspec/specs/sip-registration/spec.md#L341) | 1 | 47 `add-registration-refresh` | Domain | Planned | — |
| 34 | [Last registration transport report](../handoff/openspec/specs/sip-registration/spec.md#L350) | 1 | 47 `add-registration-refresh` | Domain | Planned | — |
| 35 | [Registration Service-Route exposure](../handoff/openspec/specs/sip-registration/spec.md#L359) | 1 | 47 `add-registration-refresh` | Domain | Planned | — |

## sip-routing

The [default lookup](architecture.md#name-resolution) uses Go's platform resolver. Change 31 tests inline literal and platform completion for requirement 25. Its remaining cold DNS scenario and full acceptance belong to 77 in the [configured DNS track](roadmap.md#configured-dns).

[handoff/openspec/specs/sip-routing/spec.md](../handoff/openspec/specs/sip-routing/spec.md) · [Reuse decisions](stdlib.md#sip-routing)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Read-only request destination selection](../handoff/openspec/specs/sip-routing/spec.md#L11) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 2 | [Selected URI host and port](../handoff/openspec/specs/sip-routing/spec.md#L25) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 3 | [SIP URI transport preference](../handoff/openspec/specs/sip-routing/spec.md#L38) | 3 | 30 `add-route-preparation` | Domain | Planned | — |
| 4 | [Transport preference for an IPv6 literal](../handoff/openspec/specs/sip-routing/spec.md#L56) | 1 | 30 `add-route-preparation` | Domain | Planned | — |
| 5 | [SIPS security preference](../handoff/openspec/specs/sip-routing/spec.md#L64) | 3 | 30 `add-route-preparation` | Domain | Planned | — |
| 6 | [No-route request preparation](../handoff/openspec/specs/sip-routing/spec.md#L82) | 1 | 30 `add-route-preparation` | Domain | Planned | — |
| 7 | [Loose request preparation](../handoff/openspec/specs/sip-routing/spec.md#L90) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 8 | [Strict request preparation](../handoff/openspec/specs/sip-routing/spec.md#L104) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 9 | [Hidden local Route selection](../handoff/openspec/specs/sip-routing/spec.md#L118) | 1 | 30 `add-route-preparation` | Domain | Planned | — |
| 10 | [Repeat strict preparation](../handoff/openspec/specs/sip-routing/spec.md#L128) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 11 | [Restore strict request routing values](../handoff/openspec/specs/sip-routing/spec.md#L142) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 12 | [Unsupported request routing input](../handoff/openspec/specs/sip-routing/spec.md#L156) | 3 | 30 `add-route-preparation` | Domain | Planned | — |
| 13 | [Selected transport during request preparation](../handoff/openspec/specs/sip-routing/spec.md#L173) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 14 | [Request destination host lifetime](../handoff/openspec/specs/sip-routing/spec.md#L187) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 15 | [Built-in resolver transport defaults](../handoff/openspec/specs/sip-routing/spec.md#L200) | 1 | 31 `add-sip-location` | Adapt | Planned | — |
| 16 | [Built-in literal location](../handoff/openspec/specs/sip-routing/spec.md#L208) | 1 | 31 `add-sip-location` | Adapt | Planned | — |
| 17 | [Explicit-port hostname location](../handoff/openspec/specs/sip-routing/spec.md#L218) | 1 | 77 `add-configured-sip-location` | Domain | Planned | — |
| 18 | [Configured DNS address family and errors](../handoff/openspec/specs/sip-routing/spec.md#L228) | 3 | 77 `add-configured-sip-location` | Domain | Planned | — |
| 19 | [Transport-specific SRV service selection](../handoff/openspec/specs/sip-routing/spec.md#L245) | 1 | 77 `add-configured-sip-location` | Domain | Planned | — |
| 20 | [SRV endpoint result metadata](../handoff/openspec/specs/sip-routing/spec.md#L254) | 1 | 77 `add-configured-sip-location` | Domain | Planned | — |
| 21 | [SRV result priority and multiplicity](../handoff/openspec/specs/sip-routing/spec.md#L264) | 1 | 77 `add-configured-sip-location` | Domain | Planned | — |
| 22 | [Original-host fallback after unavailable SRV data](../handoff/openspec/specs/sip-routing/spec.md#L273) | 2 | 77 `add-configured-sip-location` | Domain | Planned | — |
| 23 | [Unresolved advertised SRV targets](../handoff/openspec/specs/sip-routing/spec.md#L286) | 2 | 77 `add-configured-sip-location` | Domain | Planned | — |
| 24 | [Location without configured DNS](../handoff/openspec/specs/sip-routing/spec.md#L300) | 1 | 31 `add-sip-location` | Adapt | Planned | — |
| 25 | [Built-in resolution completion](../handoff/openspec/specs/sip-routing/spec.md#L309) | 2 | 77 `add-configured-sip-location` | Domain | Planned | — |
| 26 | [Fully cached location completion](../handoff/openspec/specs/sip-routing/spec.md#L322) | 1 | 77 `add-configured-sip-location` | Domain | Planned | — |
| 27 | [Application resolver substitution](../handoff/openspec/specs/sip-routing/spec.md#L331) | 2 | 31 `add-sip-location` | Domain | Planned | — |
| 28 | [Application resolver reset](../handoff/openspec/specs/sip-routing/spec.md#L346) | 1 | 31 `add-sip-location` | Domain | Planned | — |
| 29 | [Received peer address on the top Via](../handoff/openspec/specs/sip-routing/spec.md#L355) | 1 | 30 `add-route-preparation` | Domain | Planned | — |
| 30 | [Populate requested Via response port](../handoff/openspec/specs/sip-routing/spec.md#L364) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 31 | [Immediate TCP response destination](../handoff/openspec/specs/sip-routing/spec.md#L377) | 1 | 30 `add-route-preparation` | Domain | Planned | — |
| 32 | [UDP maddr response destination](../handoff/openspec/specs/sip-routing/spec.md#L386) | 1 | 30 `add-route-preparation` | Domain | Planned | — |
| 33 | [UDP response destination with rport](../handoff/openspec/specs/sip-routing/spec.md#L395) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 34 | [UDP response destination without rport](../handoff/openspec/specs/sip-routing/spec.md#L411) | 1 | 30 `add-route-preparation` | Domain | Planned | — |
| 35 | [Response host candidate fields](../handoff/openspec/specs/sip-routing/spec.md#L420) | 2 | 30 `add-route-preparation` | Domain | Planned | — |
| 36 | [Response destination result ownership](../handoff/openspec/specs/sip-routing/spec.md#L434) | 1 | 30 `add-route-preparation` | Domain | Planned | — |

## sip-session-recording

[handoff/openspec/specs/sip-session-recording/spec.md](../handoff/openspec/specs/sip-session-recording/spec.md) · [Reuse decisions](stdlib.md#sip-session-recording)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Independent recording dialog](../handoff/openspec/specs/sip-session-recording/spec.md#L9) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 2 | [Recording capability and enablement](../handoff/openspec/specs/sip-session-recording/spec.md#L19) | 2 | 75 `add-recording-dialog` | Domain | Planned | — |
| 3 | [Recording role markers on the wire](../handoff/openspec/specs/sip-session-recording/spec.md#L33) | 2 | 75 `add-recording-dialog` | Domain | Planned | — |
| 4 | [SRC invitation classification](../handoff/openspec/specs/sip-session-recording/spec.md#L48) | 2 | 75 `add-recording-dialog` | Domain | Planned | — |
| 5 | [Required recording invitation policy](../handoff/openspec/specs/sip-session-recording/spec.md#L62) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 6 | [Initial SRC full SDP requirement](../handoff/openspec/specs/sip-session-recording/spec.md#L72) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 7 | [Initial offer label verification](../handoff/openspec/specs/sip-session-recording/spec.md#L81) | 2 | 75 `add-recording-dialog` | Domain | Planned | — |
| 8 | [Initial recording metadata verification](../handoff/openspec/specs/sip-session-recording/spec.md#L97) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 9 | [SRC initiated offer and answer](../handoff/openspec/specs/sip-session-recording/spec.md#L106) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 10 | [SRS initiated offerless exchange](../handoff/openspec/specs/sip-session-recording/spec.md#L116) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 11 | [SRS invitation recognition](../handoff/openspec/specs/sip-session-recording/spec.md#L128) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 12 | [Full SDP interoperability for recording](../handoff/openspec/specs/sip-session-recording/spec.md#L137) | 2 | 75 `add-recording-dialog` | External | Planned | — |
| 13 | [Explicit zero-media recording SDP](../handoff/openspec/specs/sip-session-recording/spec.md#L153) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 14 | [Recording media direction and position](../handoff/openspec/specs/sip-session-recording/spec.md#L163) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 15 | [Recordable stream changes](../handoff/openspec/specs/sip-session-recording/spec.md#L173) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 16 | [Recording stream label association](../handoff/openspec/specs/sip-session-recording/spec.md#L182) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 17 | [Recording metadata media type](../handoff/openspec/specs/sip-session-recording/spec.md#L192) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 18 | [Recording multipart composition](../handoff/openspec/specs/sip-session-recording/spec.md#L202) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 19 | [Raw recording metadata discovery](../handoff/openspec/specs/sip-session-recording/spec.md#L211) | 1 | 75 `add-recording-dialog` | Domain | Planned | — |
| 20 | [Recording metadata document](../handoff/openspec/specs/sip-session-recording/spec.md#L221) | 1 | 76 `add-recording-updates` | Application | Planned | — |
| 21 | [Recording metadata identity across sources](../handoff/openspec/specs/sip-session-recording/spec.md#L230) | 1 | 76 `add-recording-updates` | Application | Planned | — |
| 22 | [Distinct recording update without metadata](../handoff/openspec/specs/sip-session-recording/spec.md#L241) | 1 | 76 `add-recording-updates` | Domain | Planned | — |
| 23 | [Recording update verification policy](../handoff/openspec/specs/sip-session-recording/spec.md#L251) | 2 | 76 `add-recording-updates` | Domain | Planned | — |
| 24 | [Recording update rejection](../handoff/openspec/specs/sip-session-recording/spec.md#L266) | 1 | 76 `add-recording-updates` | Domain | Planned | — |
| 25 | [Accepted metadata-only UPDATE](../handoff/openspec/specs/sip-session-recording/spec.md#L276) | 1 | 76 `add-recording-updates` | Domain | Planned | — |
| 26 | [Metadata carried in an offerless re-INVITE](../handoff/openspec/specs/sip-session-recording/spec.md#L287) | 2 | 76 `add-recording-updates` | Domain | Planned | — |
| 27 | [Accepted combined recording update](../handoff/openspec/specs/sip-session-recording/spec.md#L306) | 2 | 76 `add-recording-updates` | Domain | Planned | — |
| 28 | [Recording metadata notification lifetime](../handoff/openspec/specs/sip-session-recording/spec.md#L320) | 1 | 76 `add-recording-updates` | Domain | Planned | — |
| 29 | [Recording update retransmission](../handoff/openspec/specs/sip-session-recording/spec.md#L330) | 1 | 76 `add-recording-updates` | Domain | Planned | — |
| 30 | [Recording snapshot baseline and partial changes](../handoff/openspec/specs/sip-session-recording/spec.md#L341) | 1 | 76 `add-recording-updates` | Application | Planned | — |
| 31 | [SRS snapshot request](../handoff/openspec/specs/sip-session-recording/spec.md#L351) | 1 | 76 `add-recording-updates` | Application | Planned | — |
| 32 | [SRC snapshot response transaction](../handoff/openspec/specs/sip-session-recording/spec.md#L361) | 1 | 76 `add-recording-updates` | Application | Planned | — |
| 33 | [Recording extension and body failures](../handoff/openspec/specs/sip-session-recording/spec.md#L372) | 1 | 76 `add-recording-updates` | Domain | Planned | — |
| 34 | [Recording signaling protection](../handoff/openspec/specs/sip-session-recording/spec.md#L381) | 1 | 75 `add-recording-dialog` | Adapt | Planned | — |

## sip-transfer

[handoff/openspec/specs/sip-transfer/spec.md](../handoff/openspec/specs/sip-transfer/spec.md) · [Reuse decisions](stdlib.md#sip-transfer)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [REFER capability](../handoff/openspec/specs/sip-transfer/spec.md#L9) | 1 | 73 `add-refer` | Domain | Planned | — |
| 2 | [REFER preparation and submission](../handoff/openspec/specs/sip-transfer/spec.md#L19) | 1 | 73 `add-refer` | Domain | Planned | — |
| 3 | [Refer-To field form](../handoff/openspec/specs/sip-transfer/spec.md#L30) | 2 | 73 `add-refer` | Domain | Planned | — |
| 4 | [Refer-To cardinality rejection](../handoff/openspec/specs/sip-transfer/spec.md#L45) | 1 | 73 `add-refer` | Domain | Planned | — |
| 5 | [REFER report media offer](../handoff/openspec/specs/sip-transfer/spec.md#L54) | 1 | 73 `add-refer` | Domain | Planned | — |
| 6 | [REFER dialog selection](../handoff/openspec/specs/sip-transfer/spec.md#L63) | 2 | 73 `add-refer` | Domain | Planned | — |
| 7 | [Target-Dialog association for REFER](../handoff/openspec/specs/sip-transfer/spec.md#L79) | 1 | 73 `add-refer` | Domain | Planned | — |
| 8 | [Contact on REFER acceptance](../handoff/openspec/specs/sip-transfer/spec.md#L90) | 1 | 73 `add-refer` | Domain | Planned | — |
| 9 | [REFER acceptance response](../handoff/openspec/specs/sip-transfer/spec.md#L99) | 2 | 73 `add-refer` | Domain | Planned | — |
| 10 | [REFER acceptance and action outcome](../handoff/openspec/specs/sip-transfer/spec.md#L114) | 2 | 73 `add-refer` | Domain | Planned | — |
| 11 | [Application control of the referenced action](../handoff/openspec/specs/sip-transfer/spec.md#L130) | 1 | 73 `add-refer` | Application | Planned | — |
| 12 | [Initial refer notification](../handoff/openspec/specs/sip-transfer/spec.md#L139) | 1 | 73 `add-refer` | Domain | Planned | — |
| 13 | [Refer subscription duration](../handoff/openspec/specs/sip-transfer/spec.md#L149) | 1 | 73 `add-refer` | Domain | Planned | — |
| 14 | [Refer notification identity](../handoff/openspec/specs/sip-transfer/spec.md#L160) | 2 | 73 `add-refer` | Domain | Planned | — |
| 15 | [Independent forked refer subscriptions](../handoff/openspec/specs/sip-transfer/spec.md#L177) | 1 | 73 `add-refer` | Domain | Planned | — |
| 16 | [Refer status fragment](../handoff/openspec/specs/sip-transfer/spec.md#L188) | 1 | 73 `add-refer` | Domain | Planned | — |
| 17 | [Refer status construction](../handoff/openspec/specs/sip-transfer/spec.md#L197) | 1 | 73 `add-refer` | Domain | Planned | — |
| 18 | [Refer notification delivery and disposition](../handoff/openspec/specs/sip-transfer/spec.md#L206) | 1 | 73 `add-refer` | Domain | Planned | — |
| 19 | [Refer current status report](../handoff/openspec/specs/sip-transfer/spec.md#L216) | 1 | 73 `add-refer` | Domain | Planned | — |
| 20 | [Normal refer report termination](../handoff/openspec/specs/sip-transfer/spec.md#L226) | 1 | 73 `add-refer` | Domain | Planned | — |
| 21 | [Intermediate refer notification frequency](../handoff/openspec/specs/sip-transfer/spec.md#L236) | 1 | 73 `add-refer` | Domain | Planned | — |
| 22 | [Refer refresh and unsubscribe](../handoff/openspec/specs/sip-transfer/spec.md#L246) | 1 | 73 `add-refer` | Domain | Planned | — |
| 23 | [Optional refer subscription profiles](../handoff/openspec/specs/sip-transfer/spec.md#L257) | 2 | 73 `add-refer` | Domain | Planned | — |
| 24 | [Replaces capability](../handoff/openspec/specs/sip-transfer/spec.md#L273) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 25 | [Replaces header representation](../handoff/openspec/specs/sip-transfer/spec.md#L282) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 26 | [Invalid Replaces request combinations](../handoff/openspec/specs/sip-transfer/spec.md#L292) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 27 | [Verification without Replaces](../handoff/openspec/specs/sip-transfer/spec.md#L301) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 28 | [Replaces dialog identity match](../handoff/openspec/specs/sip-transfer/spec.md#L310) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 29 | [Replaces missing or ineligible identity](../handoff/openspec/specs/sip-transfer/spec.md#L321) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 30 | [Replaces confirmed dialog eligibility](../handoff/openspec/specs/sip-transfer/spec.md#L330) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 31 | [Replaces early dialog eligibility](../handoff/openspec/specs/sip-transfer/spec.md#L339) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 32 | [Outgoing early dialog replacement restriction](../handoff/openspec/specs/sip-transfer/spec.md#L349) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 33 | [Replaces known terminated dialog](../handoff/openspec/specs/sip-transfer/spec.md#L359) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 34 | [Replaces verification result and guarded access](../handoff/openspec/specs/sip-transfer/spec.md#L369) | 2 | 74 `add-replaces` | Domain | Planned | — |
| 35 | [Application-authorized dialog replacement](../handoff/openspec/specs/sip-transfer/spec.md#L384) | 2 | 74 `add-replaces` | Domain | Planned | — |
| 36 | [Attended transfer URI header mapping](../handoff/openspec/specs/sip-transfer/spec.md#L399) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 37 | [Eligibility to send a URI-derived replacement request](../handoff/openspec/specs/sip-transfer/spec.md#L410) | 1 | 74 `add-replaces` | Domain | Planned | — |
| 38 | [Implicit refer SUBSCRIBE admission](../handoff/openspec/specs/sip-transfer/spec.md#L419) | 3 | 73 `add-refer` | Domain | Planned | — |

## sip-transports

[handoff/openspec/specs/sip-transports/spec.md](../handoff/openspec/specs/sip-transports/spec.md) · [Reuse decisions](stdlib.md#sip-transports)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Network transport type metadata](../handoff/openspec/specs/sip-transports/spec.md#L9) | 1 | 25 `add-loop-transport` | Domain | Planned | — |
| 2 | [Transport lookup by protocol name](../handoff/openspec/specs/sip-transports/spec.md#L22) | 2 | 25 `add-loop-transport` | Domain | Planned | — |
| 3 | [Local transport type distinction](../handoff/openspec/specs/sip-transports/spec.md#L36) | 1 | 25 `add-loop-transport` | Domain | Planned | — |
| 4 | [SIP datagram isolation](../handoff/openspec/specs/sip-transports/spec.md#L45) | 1 | 26 `add-udp-dispatch` | Domain | Planned | — |
| 5 | [SIP stream boundaries](../handoff/openspec/specs/sip-transports/spec.md#L55) | 4 | 29 `add-tls-transport` | Domain | Planned | — |
| 6 | [Explicit transport send outcomes](../handoff/openspec/specs/sip-transports/spec.md#L80) | 3 | 25 `add-loop-transport` | Domain | Planned | — |
| 7 | [UDP activation](../handoff/openspec/specs/sip-transports/spec.md#L102) | 2 | 26 `add-udp-dispatch` | Adapt | Planned | — |
| 8 | [UDP attachment](../handoff/openspec/specs/sip-transports/spec.md#L117) | 1 | 26 `add-udp-dispatch` | Adapt | Planned | — |
| 9 | [UDP published identity](../handoff/openspec/specs/sip-transports/spec.md#L127) | 2 | 26 `add-udp-dispatch` | Adapt | Planned | — |
| 10 | [UDP receive operation count](../handoff/openspec/specs/sip-transports/spec.md#L143) | 1 | 26 `add-udp-dispatch` | Adapt | Planned | — |
| 11 | [SIP UDP transmission](../handoff/openspec/specs/sip-transports/spec.md#L153) | 1 | 26 `add-udp-dispatch` | Direct | Planned | — |
| 12 | [SIP UDP receive metadata](../handoff/openspec/specs/sip-transports/spec.md#L163) | 1 | 26 `add-udp-dispatch` | Adapt | Planned | — |
| 13 | [UDP pause with socket retention](../handoff/openspec/specs/sip-transports/spec.md#L173) | 1 | 27 `add-udp-restart` | Adapt | Planned | — |
| 14 | [UDP restart on the retained socket](../handoff/openspec/specs/sip-transports/spec.md#L183) | 1 | 27 `add-udp-restart` | Adapt | Planned | — |
| 15 | [UDP pause with socket closure](../handoff/openspec/specs/sip-transports/spec.md#L194) | 1 | 27 `add-udp-restart` | Adapt | Planned | — |
| 16 | [UDP restart with socket replacement](../handoff/openspec/specs/sip-transports/spec.md#L203) | 2 | 27 `add-udp-restart` | Adapt | Planned | — |
| 17 | [UDP pause and restart calling conditions](../handoff/openspec/specs/sip-transports/spec.md#L219) | 1 | 27 `add-udp-restart` | Adapt | Planned | — |
| 18 | [UDP and loop graceful shutdown](../handoff/openspec/specs/sip-transports/spec.md#L229) | 1 | 26 `add-udp-dispatch` | Adapt | Planned | — |
| 19 | [UDP and loop reference lifetime](../handoff/openspec/specs/sip-transports/spec.md#L240) | 1 | 26 `add-udp-dispatch` | Adapt | Planned | — |
| 20 | [Local loop startup reference](../handoff/openspec/specs/sip-transports/spec.md#L252) | 1 | 25 `add-loop-transport` | Domain | Planned | — |
| 21 | [Local loop reflection](../handoff/openspec/specs/sip-transports/spec.md#L261) | 1 | 25 `add-loop-transport` | Domain | Planned | — |
| 22 | [Local loop delay controls](../handoff/openspec/specs/sip-transports/spec.md#L272) | 4 | 25 `add-loop-transport` | Domain | Planned | — |
| 23 | [Local loop discard mode](../handoff/openspec/specs/sip-transports/spec.md#L304) | 1 | 25 `add-loop-transport` | Domain | Planned | — |
| 24 | [Local loop mode setting results](../handoff/openspec/specs/sip-transports/spec.md#L314) | 1 | 25 `add-loop-transport` | Domain | Planned | — |
| 25 | [Local loop simulated send failure](../handoff/openspec/specs/sip-transports/spec.md#L324) | 2 | 25 `add-loop-transport` | Domain | Planned | — |
| 26 | [TCP listener registration](../handoff/openspec/specs/sip-transports/spec.md#L342) | 4 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 27 | [TCP acquisition and establishment](../handoff/openspec/specs/sip-transports/spec.md#L368) | 2 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 28 | [TCP reuse by peer endpoint](../handoff/openspec/specs/sip-transports/spec.md#L384) | 2 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 29 | [TCP acquisition selector precedence](../handoff/openspec/specs/sip-transports/spec.md#L399) | 2 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 30 | [TCP receive metadata](../handoff/openspec/specs/sip-transports/spec.md#L415) | 2 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 31 | [TCP bidirectional delivery](../handoff/openspec/specs/sip-transports/spec.md#L433) | 1 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 32 | [TCP sends pending during establishment](../handoff/openspec/specs/sip-transports/spec.md#L443) | 1 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 33 | [TCP connection failure with a pending send](../handoff/openspec/specs/sip-transports/spec.md#L455) | 1 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 34 | [TCP endpoint event processing](../handoff/openspec/specs/sip-transports/spec.md#L468) | 1 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 35 | [TCP graceful shutdown](../handoff/openspec/specs/sip-transports/spec.md#L479) | 1 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 36 | [TCP forced shutdown](../handoff/openspec/specs/sip-transports/spec.md#L491) | 1 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 37 | [TCP peer EOF lifecycle](../handoff/openspec/specs/sip-transports/spec.md#L501) | 1 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 38 | [TCP reference lifetime](../handoff/openspec/specs/sip-transports/spec.md#L511) | 2 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 39 | [TCP initial inbound inactivity timeout](../handoff/openspec/specs/sip-transports/spec.md#L527) | 1 | 28 `add-tcp-transport` | Adapt | Planned | — |
| 40 | [TLS listener registration](../handoff/openspec/specs/sip-transports/spec.md#L537) | 2 | 29 `add-tls-transport` | Adapt | Planned | — |
| 41 | [TLS acquisition and establishment](../handoff/openspec/specs/sip-transports/spec.md#L552) | 2 | 29 `add-tls-transport` | Adapt | Planned | — |
| 42 | [TLS connected state information](../handoff/openspec/specs/sip-transports/spec.md#L568) | 1 | 29 `add-tls-transport` | Adapt | Planned | — |
| 43 | [TLS send completion](../handoff/openspec/specs/sip-transports/spec.md#L578) | 2 | 29 `add-tls-transport` | Adapt | Planned | — |
| 44 | [TLS reuse for the same peer and name](../handoff/openspec/specs/sip-transports/spec.md#L597) | 1 | 29 `add-tls-transport` | Adapt | Planned | — |
| 45 | [TLS receive metadata](../handoff/openspec/specs/sip-transports/spec.md#L607) | 1 | 29 `add-tls-transport` | Adapt | Planned | — |
| 46 | [TLS server verification outcomes](../handoff/openspec/specs/sip-transports/spec.md#L619) | 3 | 29 `add-tls-transport` | Adapt | Planned | — |
| 47 | [TLS establishment failure with a pending send](../handoff/openspec/specs/sip-transports/spec.md#L642) | 1 | 29 `add-tls-transport` | Adapt | Planned | — |
| 48 | [TLS required client certificate](../handoff/openspec/specs/sip-transports/spec.md#L654) | 1 | 29 `add-tls-transport` | Adapt | Planned | — |
| 49 | [TLS forced shutdown and reference lifetime](../handoff/openspec/specs/sip-transports/spec.md#L666) | 1 | 29 `add-tls-transport` | Adapt | Planned | — |

## sip-uris

[handoff/openspec/specs/sip-uris/spec.md](../handoff/openspec/specs/sip-uris/spec.md) · [Reuse decisions](stdlib.md#sip-uris)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Counted URI parse input](../handoff/openspec/specs/sip-uris/spec.md#L9) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 2 | [Independent URI clones](../handoff/openspec/specs/sip-uris/spec.md#L19) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 3 | [SIP URI components](../handoff/openspec/specs/sip-uris/spec.md#L30) | 3 | 08 `add-sip-uri` | Domain | Planned | — |
| 4 | [SIP URI percent-encoded components](../handoff/openspec/specs/sip-uris/spec.md#L51) | 3 | 08 `add-sip-uri` | Domain | Planned | — |
| 5 | [Recognized SIP URI parameters](../handoff/openspec/specs/sip-uris/spec.md#L73) | 2 | 08 `add-sip-uri` | Domain | Planned | — |
| 6 | [SIP URI rendering by operation context](../handoff/openspec/specs/sip-uris/spec.md#L90) | 2 | 08 `add-sip-uri` | Domain | Planned | — |
| 7 | [Configurable From or To port rendering](../handoff/openspec/specs/sip-uris/spec.md#L114) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 8 | [Standards syntax for empty SIP URI headers](../handoff/openspec/specs/sip-uris/spec.md#L125) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 9 | [Permitted SIP URI components in SIP fields](../handoff/openspec/specs/sip-uris/spec.md#L135) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 10 | [Protocol use of SIP URI transport and TTL](../handoff/openspec/specs/sip-uris/spec.md#L145) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 11 | [SIP URI identity comparison](../handoff/openspec/specs/sip-uris/spec.md#L155) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 12 | [Standards comparison of SIP URI IP literals](../handoff/openspec/specs/sip-uris/spec.md#L167) | 1 | 08 `add-sip-uri` | Direct | Planned | — |
| 13 | [SIP URI header comparison](../handoff/openspec/specs/sip-uris/spec.md#L176) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 14 | [Standard telephone URI usage](../handoff/openspec/specs/sip-uris/spec.md#L187) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 15 | [Name-address syntax for enclosing SIP fields](../handoff/openspec/specs/sip-uris/spec.md#L196) | 1 | 12 `add-routing-fields` | Domain | Planned | — |
| 16 | [Standalone SIP URI parse failures](../handoff/openspec/specs/sip-uris/spec.md#L205) | 3 | 08 `add-sip-uri` | Domain | Planned | — |
| 17 | [SIP URI numeric port and TTL representation](../handoff/openspec/specs/sip-uris/spec.md#L227) | 3 | 08 `add-sip-uri` | Domain | Planned | — |
| 18 | [From or To standalone parsing convention](../handoff/openspec/specs/sip-uris/spec.md#L248) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 19 | [SIP URI comparison by operation context](../handoff/openspec/specs/sip-uris/spec.md#L257) | 5 | 08 `add-sip-uri` | Domain | Planned | — |
| 20 | [SIP URI extension parameter comparison](../handoff/openspec/specs/sip-uris/spec.md#L295) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 21 | [Bounded plain SIP URI rendering](../handoff/openspec/specs/sip-uris/spec.md#L306) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 22 | [Independent SIP URI operations in concurrent use](../handoff/openspec/specs/sip-uris/spec.md#L317) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 23 | [SIP URI scheme selection](../handoff/openspec/specs/sip-uris/spec.md#L327) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 24 | [SIP URI assignment](../handoff/openspec/specs/sip-uris/spec.md#L337) | 1 | 08 `add-sip-uri` | Domain | Planned | — |
| 25 | [Telephone URI number representation](../handoff/openspec/specs/sip-uris/spec.md#L347) | 2 | 09 `add-uri-forms` | Domain | Planned | — |
| 26 | [Telephone URI parameter representation](../handoff/openspec/specs/sip-uris/spec.md#L361) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 27 | [Standalone telephone URI parse failures](../handoff/openspec/specs/sip-uris/spec.md#L371) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 28 | [Telephone URI rendering](../handoff/openspec/specs/sip-uris/spec.md#L380) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 29 | [Telephone URI number and scope comparison](../handoff/openspec/specs/sip-uris/spec.md#L390) | 3 | 09 `add-uri-forms` | Domain | Planned | — |
| 30 | [Telephone URI parameter set comparison](../handoff/openspec/specs/sip-uris/spec.md#L412) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 31 | [Standalone telephone number comparison](../handoff/openspec/specs/sip-uris/spec.md#L423) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 32 | [Opaque URI representation](../handoff/openspec/specs/sip-uris/spec.md#L433) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 33 | [Ordinary opaque URI parse failures](../handoff/openspec/specs/sip-uris/spec.md#L445) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 34 | [Opaque URI comparison](../handoff/openspec/specs/sip-uris/spec.md#L454) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 35 | [Name-address parse option and child lookup](../handoff/openspec/specs/sip-uris/spec.md#L466) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 36 | [Name-address display representation](../handoff/openspec/specs/sip-uris/spec.md#L477) | 2 | 09 `add-uri-forms` | Domain | Planned | — |
| 37 | [Standalone name-address parse failures](../handoff/openspec/specs/sip-uris/spec.md#L491) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 38 | [Bracketed parameters in the From or To parse profile](../handoff/openspec/specs/sip-uris/spec.md#L500) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 39 | [Name-address rendering by operation context](../handoff/openspec/specs/sip-uris/spec.md#L510) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 40 | [Name-address utility comparison](../handoff/openspec/specs/sip-uris/spec.md#L520) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 41 | [Name-address construction and assignment](../handoff/openspec/specs/sip-uris/spec.md#L532) | 1 | 09 `add-uri-forms` | Domain | Planned | — |
| 42 | [URI utility output bounds](../handoff/openspec/specs/sip-uris/spec.md#L542) | 1 | 09 `add-uri-forms` | Domain | Planned | — |

## text-utilities

[handoff/openspec/specs/text-utilities/spec.md](../handoff/openspec/specs/text-utilities/spec.md) · [Reuse decisions](stdlib.md#text-utilities)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Percent escaping by allowed byte set](../handoff/openspec/specs/text-utilities/spec.md#L9) | 2 | 01 `add-counted-text` | Adapt | Planned | — |
| 2 | [Bounded percent encoding](../handoff/openspec/specs/text-utilities/spec.md#L25) | 3 | 01 `add-counted-text` | Adapt | Planned | — |
| 3 | [Single-pass percent decoding](../handoff/openspec/specs/text-utilities/spec.md#L44) | 4 | 01 `add-counted-text` | Adapt | Planned | — |
| 4 | [Percent decoder result lifetime](../handoff/openspec/specs/text-utilities/spec.md#L69) | 3 | 01 `add-counted-text` | Adapt | Planned | — |
| 5 | [Counted byte views](../handoff/openspec/specs/text-utilities/spec.md#L90) | 2 | 01 `add-counted-text` | Direct | Planned | — |
| 6 | [Independent counted duplication](../handoff/openspec/specs/text-utilities/spec.md#L106) | 1 | 01 `add-counted-text` | Adapt | Planned | — |
| 7 | [Bounded counted copying](../handoff/openspec/specs/text-utilities/spec.md#L116) | 3 | 01 `add-counted-text` | Adapt | Planned | — |
| 8 | [ASCII lexicographic comparison](../handoff/openspec/specs/text-utilities/spec.md#L137) | 2 | 01 `add-counted-text` | Adapt | Planned | — |
| 9 | [Trimming ASCII whitespace](../handoff/openspec/specs/text-utilities/spec.md#L151) | 2 | 01 `add-counted-text` | Direct | Planned | — |
| 10 | [Checked decimal prefix conversion](../handoff/openspec/specs/text-utilities/spec.md#L165) | 2 | 01 `add-counted-text` | Adapt | Planned | — |
| 11 | [Checked decimal syntax failure](../handoff/openspec/specs/text-utilities/spec.md#L179) | 1 | 01 `add-counted-text` | Adapt | Planned | — |
| 12 | [Checked decimal range handling](../handoff/openspec/specs/text-utilities/spec.md#L189) | 2 | 01 `add-counted-text` | Adapt | Planned | — |
| 13 | [Basic unsigned decimal zero result](../handoff/openspec/specs/text-utilities/spec.md#L204) | 1 | 01 `add-counted-text` | Adapt | Planned | — |
| 14 | [Unpadded unsigned decimal formatting](../handoff/openspec/specs/text-utilities/spec.md#L213) | 1 | 01 `add-counted-text` | Adapt | Planned | — |
| 15 | [Counted scanner session](../handoff/openspec/specs/text-utilities/spec.md#L222) | 2 | 02 `add-byte-scanner` | Domain | Planned | — |
| 16 | [Scanner byte sets](../handoff/openspec/specs/text-utilities/spec.md#L238) | 2 | 02 `add-byte-scanner` | Domain | Planned | — |
| 17 | [Scanner membership lookahead](../handoff/openspec/specs/text-utilities/spec.md#L255) | 2 | 02 `add-byte-scanner` | Domain | Planned | — |
| 18 | [Scanner membership consumption](../handoff/openspec/specs/text-utilities/spec.md#L271) | 1 | 02 `add-byte-scanner` | Domain | Planned | — |
| 19 | [Scanner fixed-count operations](../handoff/openspec/specs/text-utilities/spec.md#L281) | 2 | 02 `add-byte-scanner` | Domain | Planned | — |
| 20 | [Scanner delimiter boundaries](../handoff/openspec/specs/text-utilities/spec.md#L298) | 2 | 02 `add-byte-scanner` | Domain | Planned | — |
| 21 | [Scanner quoted spans](../handoff/openspec/specs/text-utilities/spec.md#L314) | 1 | 02 `add-byte-scanner` | Domain | Planned | — |
| 22 | [Scanner whitespace skipping](../handoff/openspec/specs/text-utilities/spec.md#L324) | 4 | 02 `add-byte-scanner` | Domain | Planned | — |
| 23 | [Scanner explicit line movement](../handoff/openspec/specs/text-utilities/spec.md#L354) | 2 | 02 `add-byte-scanner` | Domain | Planned | — |
| 24 | [Scanner syntax-error notification](../handoff/openspec/specs/text-utilities/spec.md#L370) | 2 | 02 `add-byte-scanner` | Domain | Planned | — |

## timer-scheduling

[handoff/openspec/specs/timer-scheduling/spec.md](../handoff/openspec/specs/timer-scheduling/spec.md) · [Reuse decisions](stdlib.md#timer-scheduling)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Initial timer state](../handoff/openspec/specs/timer-scheduling/spec.md#L9) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 2 | [Relative-delay scheduling](../handoff/openspec/specs/timer-scheduling/spec.md#L17) | 2 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 3 | [Relative deadline reference](../handoff/openspec/specs/timer-scheduling/spec.md#L33) | 1 | 04 `add-timer-scheduling` | Adapt | Planned | — |
| 4 | [Zero-delay eligibility](../handoff/openspec/specs/timer-scheduling/spec.md#L42) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 5 | [Rejection of duplicate schedules](../handoff/openspec/specs/timer-scheduling/spec.md#L52) | 2 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 6 | [Pending state after the deadline](../handoff/openspec/specs/timer-scheduling/spec.md#L73) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 7 | [No expiry before the deadline](../handoff/openspec/specs/timer-scheduling/spec.md#L83) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 8 | [One-shot expiry callback](../handoff/openspec/specs/timer-scheduling/spec.md#L92) | 2 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 9 | [Cancellation of a pending entry](../handoff/openspec/specs/timer-scheduling/spec.md#L110) | 2 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 10 | [Cancellation of an inactive entry](../handoff/openspec/specs/timer-scheduling/spec.md#L128) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 11 | [Timer entry reuse](../handoff/openspec/specs/timer-scheduling/spec.md#L137) | 3 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 12 | [Poll processing count](../handoff/openspec/specs/timer-scheduling/spec.md#L158) | 2 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 13 | [Configured polling limit](../handoff/openspec/specs/timer-scheduling/spec.md#L172) | 3 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 14 | [Previous polling limit](../handoff/openspec/specs/timer-scheduling/spec.md#L193) | 1 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 15 | [Processing all due entries within the limit](../handoff/openspec/specs/timer-scheduling/spec.md#L202) | 2 | 04 `add-timer-scheduling` | Domain | Planned | — |
| 16 | [Deadline priority in a limited poll](../handoff/openspec/specs/timer-scheduling/spec.md#L222) | 1 | 04 `add-timer-scheduling` | Adapt | Planned | — |
| 17 | [Earliest pending deadline](../handoff/openspec/specs/timer-scheduling/spec.md#L232) | 2 | 04 `add-timer-scheduling` | Adapt | Planned | — |
| 18 | [Optional remaining delay from polling](../handoff/openspec/specs/timer-scheduling/spec.md#L247) | 4 | 04 `add-timer-scheduling` | Adapt | Planned | — |

## xml-utilities

[handoff/openspec/specs/xml-utilities/spec.md](../handoff/openspec/specs/xml-utilities/spec.md) · [Reuse decisions](stdlib.md#xml-utilities)

| # | Requirement | Scenarios | Change | Reuse | Status | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | [Counted XML parsing](../handoff/openspec/specs/xml-utilities/spec.md#L9) | 2 | 60 `add-xml-tree` | Adapt | Planned | — |
| 2 | [Parsed element tree](../handoff/openspec/specs/xml-utilities/spec.md#L25) | 2 | 60 `add-xml-tree` | Adapt | Planned | — |
| 3 | [Parsed leaf text bytes](../handoff/openspec/specs/xml-utilities/spec.md#L41) | 3 | 60 `add-xml-tree` | Adapt | Planned | — |
| 4 | [Parsed quoted attribute bytes](../handoff/openspec/specs/xml-utilities/spec.md#L60) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 5 | [Parsed XML reference spelling](../handoff/openspec/specs/xml-utilities/spec.md#L69) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 6 | [Omitted XML prolog and processing instructions](../handoff/openspec/specs/xml-utilities/spec.md#L78) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 7 | [Parsed tree storage lifetime](../handoff/openspec/specs/xml-utilities/spec.md#L87) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 8 | [Sequential parsing result stability](../handoff/openspec/specs/xml-utilities/spec.md#L98) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 9 | [Ordinary XML parse failures](../handoff/openspec/specs/xml-utilities/spec.md#L108) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 10 | [Constructed element and attribute bytes](../handoff/openspec/specs/xml-utilities/spec.md#L117) | 2 | 60 `add-xml-tree` | Adapt | Planned | — |
| 11 | [Tree append order](../handoff/openspec/specs/xml-utilities/spec.md#L133) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 12 | [Independent subtree duplication](../handoff/openspec/specs/xml-utilities/spec.md#L142) | 2 | 60 `add-xml-tree` | Adapt | Planned | — |
| 13 | [ASCII element lookup comparisons](../handoff/openspec/specs/xml-utilities/spec.md#L159) | 1 | 60 `add-xml-tree` | Domain | Planned | — |
| 14 | [Attribute lookup](../handoff/openspec/specs/xml-utilities/spec.md#L169) | 1 | 60 `add-xml-tree` | Domain | Planned | — |
| 15 | [Direct child lookup order](../handoff/openspec/specs/xml-utilities/spec.md#L182) | 2 | 60 `add-xml-tree` | Domain | Planned | — |
| 16 | [Next sibling lookup order](../handoff/openspec/specs/xml-utilities/spec.md#L198) | 1 | 60 `add-xml-tree` | Domain | Planned | — |
| 17 | [Element lookup predicates](../handoff/openspec/specs/xml-utilities/spec.md#L209) | 2 | 60 `add-xml-tree` | Domain | Planned | — |
| 18 | [Ordered XML serialization](../handoff/openspec/specs/xml-utilities/spec.md#L226) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 19 | [Serialized lexical bytes](../handoff/openspec/specs/xml-utilities/spec.md#L236) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 20 | [Optional XML declaration](../handoff/openspec/specs/xml-utilities/spec.md#L246) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 21 | [Serialized byte count](../handoff/openspec/specs/xml-utilities/spec.md#L256) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
| 22 | [Serialization failure for insufficient capacity](../handoff/openspec/specs/xml-utilities/spec.md#L266) | 1 | 60 `add-xml-tree` | Adapt | Planned | — |
