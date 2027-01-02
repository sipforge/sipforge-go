# SipForge implementation roadmap

**Approved by the maintainer.** Rows without an implementation status are planned. The plan applies the [Go baseline](architecture.md#go-compatibility), one public `sip.Message` type, automatic progress and the approved Go requirements. Resolve the [remaining design choices](architecture.md#decisions-for-review) in their owning changes. Track progress in the [coverage matrix](coverage.md).

## How to read the plan

Apply the [approved Go adaptations](go-requirements.md#decisions-before-implementation) to each source scenario. The scope columns preserve the original inventory, including host-specific requirements that have been replaced or excluded. For an excluded operation, record the reason and test the retained observable behavior in its consumer. Do not build a compatibility API just to satisfy the original operation name.

Each row proposes one future OpenSpec change. Follow table order by default. IDs remain stable when a change moves. Changes 18–20 and 77 form the [configured DNS track](#configured-dns) outside the default SIP path. **Needs** lists prerequisite changes, including their transitive prerequisites. The linked scope gives local requirement numbers in the matrix, with an unnumbered link covering that entire capability. Acceptance examples highlight cases likely to expose design errors. Include every applicable scenario from the linked rows when scoping the actual change. Apply the [automatic progress mapping](coverage.md#automatic-progress) from the start. In each affected OpenSpec delta, identify the original clause, record its disposition and specify the replacement acceptance test. Never count an omitted contract as passing.

A row owns full acceptance. Implement and test the smaller contributing behavior when first needed, then finish the cross-layer checks in the owning row. For example, 28 tests TCP boundaries and 29 repeats them over TLS. Changes 48–49 exercise initial SDP, 52 adds re-INVITE and closes the two-way Pion requirement, and 59 checks scheduled refresh during trickling. Record partial evidence without advancing the whole requirement to verified.

Change 31 uses the platform resolver and supports the application override. It covers the inline portion of SIP routing requirement 25. Change 77 owns full acceptance including the cold configured lookup. The default endpoint can reach all core milestones without enabling the configured DNS track.

The first usable milestones are standalone SIP parsing and writing at 13, local stateless OPTIONS at 32, stateful failover at 35, registration renewal at 47 and basic call setup and teardown at 50. These are review points, with no release or support commitment.

## OpenSpec workflow

The installed CLI is OpenSpec 1.14.1 with the packaged `spec-driven` schema. The [handoff](../handoff/README.md) is a read-only target inventory. Keep project changes and accepted specs at the repository root. Never archive into the handoff.

1. Initialize the project root once with `openspec init --tools none --language en`. Check the resolved root and local workflow. Use `openspec list` to resume unfinished work and `openspec list --specs` for accepted behavior. Inspect related accepted specs with `openspec show <id> --type spec`. Read the full mapped handoff requirements and applicable standards, updates and errata.
2. With no change in flight, start only the first unblocked row. The proposed first command is `openspec new change add-counted-text --schema spec-driven`. Use `openspec status --change <name>` and `openspec instructions <artifact> --change <name> --json` for the actual paths and requirements. Confirm that planning storage points to the intended project.
3. Write the proposal and declare affected capabilities. Reuse the handoff capability names where appropriate. Write focused delta specs with testable scenarios and source references. Include Purpose for new capabilities, add only the accepted slice, and preserve complete blocks when modifying existing requirements. Write the design and then verifiable tasks, including tests and docs with each increment. Resolve material decisions before implementation.
4. For each row, check the [proposed reuse decisions](stdlib.md) against the mapped scenarios and [package boundaries](architecture.md#standard-library-reuse). Test the observable contract at its point of use. Record the Go API, any missing behavior and the reason for an adapter, dependency or custom implementation in the design. Keep requirement status independent of the reuse decision. For 01, review the module path, counted slice operations, sharing contract and benchmark fixture before creating `go.mod`. Make no standalone scaffolding packages. Later rows review their own API, limits, profile and dependency decisions. Re-split an oversized row and update its mapping before starting it.
5. Follow the apply instructions, mark tasks only after tests pass, run the [verification checks](architecture.md#verification) and request independent review. Resolve findings. Update roadmap and evidence with actual results. Run `openspec validate <name> --type change --strict --no-interactive` and `openspec validate --all --strict --no-interactive` at the project root.
6. Present the result for approval. After approval, follow the installed archive instructions and use `openspec archive <name>` with spec updates enabled. Check the accepted specs against the delta, rerun strict validation, inspect the diff, update archive references and stop. Start no subsequent change in that session.

## Go compatibility checks

- **Change 01.** Initialize the module with `go 1.25.0` and no `toolchain` directive, following the [architecture decision](architecture.md#go-compatibility). Build and test on Go 1.25 before recording compatibility.
- **Every Go change.** The [CI workflow](../.github/workflows/ci.yml) selects the latest patch of Go 1.26 and 1.27 for the root and both logging adapter modules. It sets [`GOTOOLCHAIN=local`](https://go.dev/doc/toolchain#select), records `go version` and runs build, vet, ordinary tests and race tests. A separate job runs the shared Golangci-Lint profile in each module with the toolchain version from the root `go.mod`.
- **Dependency changes.** Check direct and transitive Go requirements, including test dependencies, against 1.26.0. Review any change to the module directives before accepting it. For the nested logging adapters in 78, review each module separately and prove with an external `GOWORK=off` client that zero logging configuration adds no Zap, Zerolog or OpenTelemetry requirement to the root graph.
- **Benchmarks.** Use the current stable release and record the exact version. Compare results on the same toolchain to isolate the effect of code changes.

## Early performance checks

Include these experiments in the named changes. Keep the prototypes test-only. Record fixtures, toolchain, hardware, concurrency, limits and repeated runs in the change. Test conformance in the change that delivers each behavior.

**10–11, before 12.** At 10, measure a borrowed OPTIONS parse with input and sufficient scratch allocated outside the loop. Consume parsed fields to keep the work observable. Use `testing.AllocsPerRun` and repeated `-benchmem` runs. At 11 measure contiguous framing alone and with parsing. Target zero steady-state heap allocations for each fast path. Compare the convenience parser separately. Report malformed, fragmented, growing-scratch and diagnostic paths separately. If the target fails, profile escapes and revisit the parser and scratch APIs before relying on them. Repeat after typed fields at 13.

### Dispatch experiment

**17, before 21 and 23.** Test whether unrelated calls on one endpoint can progress under load. Every run drives network and timer events automatically. Agree on throughput, latency and memory budgets before measuring. Use the same test-only codec path, transaction logic, traffic mix, CPU and total memory budget. Generate load independently so stalls do not lower the offered rate.

| Run | Execution | Comparison |
| --- | --- | --- |
| A | One endpoint, one worker servicing all ready owners | Measure head-of-line blocking as a control. |
| B | One endpoint, bounded workers servicing independent owners | Vary worker count and batch size. Measure scaling and the cost of ordering related events. |
| C | Multiple endpoints using B with the same aggregate resources | Check whether partitioning improves performance and measure extra memory per endpoint. |

**Isolation test.** On one endpoint, hold a callback for transaction X at a barrier. With spare workers in B, require an unrelated transaction Y to receive a response and an independent timer to fire before releasing X. Use a bounded wait and always release the barrier on failure. Queue a duplicate and a timeout for X. Check that X's state transitions stay serialized and only one terminal result wins. Repeat with slow callbacks up to saturation and verify bounded queues and explicit overload behavior. Also pause the application outside callbacks and verify traffic and deadlines continue.

**Workload.** Exchange OPTIONS over an in-memory loop and UDP loopback with actual encoded messages, matching and deadlines. Drop a final response, observe a retry and cached reply, and verify one completion. Separately run INVITE → 200 → ACK → BYE → 200 on the loop. Simulate a blocking handshake awaiting a decision and race it with cancellation and shutdown. Test real TLS in 21.

**Correctness.** Replay a fixed event sequence through all three runs. Compare per-transaction callback order, required inline results, registration visibility, earlier-deadline wakeups and teardown. Check bounded growth, no duplicate terminal delivery and complete cleanup after release. Check progress without an application loop and suppression of a queued expiry when cancellation wins the delivery claim. Exercise failure during startup and close during I/O. Verify workers exit and pending holds drain.

**Measurements.** Ramp steady traffic and bursts through saturation, including held frames. For every run report p50, p95 and p99 queue delay (enqueue to dispatch) and timer lag (due time to callback start). Report offered and completed OPTIONS transactions/s and calls/s separately, CPU, goroutine count, allocations, peak pinned bytes, queue depth, drops and post-drain resources. Break out latency for unrelated traffic during a stalled callback.

**Decision.** Record isolation results, concurrency limits and scheduling costs in [ADR 0002](adr/0002-poll-and-lifetime.md). Review the [endpoint lifecycle](architecture.md#endpoint-lifecycle) and callback concurrency before export. If isolation or budgets fail, revise the internal design and repeat. Keep automatic progress in every case. Repeat on implemented paths at 33–35 and 49–50.

## Message ownership checks

Use [one message type](architecture.md#standalone-package-sip) from the standalone codec through endpoint delivery. The following checks belong to existing changes and supplement their mapped handoff scenarios.

| Change | Acceptance checks |
| --- | --- |
| 01–02, 08–10, 14, 60, 66, 69 | Parse exact-length inputs with no spare capacity. Repeat with a guard and an adjacent frame in shared storage. Verify input stability, bounds, counted output and preservation of embedded and final zero bytes. |
| 03, 23–26, 33 | Introduce [reference diagnostics](adr/0001-shared-buffers.md#reference-diagnostics) with internal ownership, then test close reports, frame holds, receive clones, send transfers and transaction handles as they appear. With tracking enabled, assert a panic on double release even with a live sibling or a full registry. Check that rejected submissions preserve the caller's handle. Accepted sends transfer exactly one reference before any inline callback. |
| 10 `add-message-envelope` | Both parse paths, construction and deep cloning yield `*sip.Message`. Serialize directly before and after a single generic row edit. Verify the source, a second parse of the same bytes and untouched body storage remain unchanged. Clone the edited message, reuse input and scratch, and verify independent headers, media parameters, binary body and application duplication behavior. Verify `RequiredCapacity` with the reported bound, a known insufficient destination, overflow and edits. Ensure sizing never invokes a body writer. Check unknown bounds, writer count errors and a single bounded invocation. |
| 13–14 | Replace Max-Forwards and check fresh typed and wire values without copying the body. Preserve borrowed multipart raw spans across unrelated edits. Verify a deep clone survives source reuse. Check multipart capacity with declared boundaries and generated part metadata. |
| 24–26 | Use the same `*sip.Message` in [`SendContext`](architecture.md#preparing-and-sending-messages) and [`ReceiveContext`](architecture.md#keeping-a-received-message). Verify `*sip.Message` satisfies `MessageView`, the interface omits edits and the concrete message rejects edits after a type assertion. Measure allocations on the callback path with diagnostics off. Check that a message clone can be edited independently, a receive clone retains its transport and a frame hold survives callback return until release. Verify pre-encoding edits invalidate stale output. |
| 25–26, 28–29, 34, 40–41 | Capture exact octets at the loop receiver, UDP peer and TCP and TLS stream readers. Compare against independent expected bytes including a body ending in NUL. Verify each frozen UDP retransmission is identical. Check that no sentinel is appended and unused capacity stays out of `EncodedBytes` and all transmissions. Check the next stream frame starts at the exact boundary. |
| 28 `add-tcp-transport` | Deliver two messages from one stream segment. Keep one frame held while processing the other. Verify independent metadata and reclaim the segment only after the last user finishes. |
| 32–35, 43–44, 46, 61–65 | Run the [same ownership checks](architecture.md#admission-and-lookup) on each prepared send. Check rejection without callback, successful queue admission, inline or deferred failure after acceptance, caller release of an unsent request and independent retained references. |
| 33, 35, 43, 49, 63, 74 | Race retirement against lookup. Require an owned handle acquired under protection, an independent snapshot or absence. Borrow only during callbacks or under a live guard. Verify one reclamation and no user code under a registry lock. |

## Performance and memory checks

[ADR 0001](adr/0001-shared-buffers.md) applies across changes. Record the workload and results with each affected requirement. Keep a separate baseline for borrowed and owned operations.

| Changes | Required measurement or invariant |
| --- | --- |
| 01–02, 08–14 | Benchmark scanner, URI and framing. Measure convenience and scratch parsing separately. Compare direct writing, one-field editing and deep cloning across body sizes. Check storage sharing, malformed input, scratch reuse and exact capacity. |
| 05–07 | Check exact output bounds and caller storage reuse. Compare standard address operations with the extended syntax and metadata cases. |
| 03–04, 15–17, 21–23 | Count outstanding holds, timers and operations. Verify queue and byte limits through abort, reset and shutdown. |
| 18–20, 77 | Measure cache size, pending subscriptions and retries during clear, reset and cancellation. Verify the default path retains no SipForge DNS resources. |
| 24–32 | Measure UDP, TCP and TLS on local peers with slow consumers. Compare tiny retained headers with whole-frame holds. Check segment reuse, cancellation and post-burst memory. |
| 33–47 | Measure transaction throughput, retransmission allocations, timer lag and memory per active and retained transaction or dialog. Check return to baseline after expiry. |
| 48–76 | Exercise long-lived sessions, large SDP and XML, forked usages, queued publications and changing snapshots. Check that obsolete frames leave the live set after replacement and release. |

## Foundations and representation

| ID | Proposed change | Needs | Handoff scope | Acceptance examples |
| --- | --- | --- | --- | --- |
| 01 | `add-counted-text` ([archived](../openspec/changes/archive/2026-12-19-add-counted-text/)) | - | [text-utilities](coverage.md#text-utilities) 1–14 | Initialize the approved module with `go 1.25.0`. Verify build and tests on Go 1.25. Exercise slices, `bytes` and `strconv` directly before adding missing operations. Benchmark borrowed slices. Check aliasing, embedded zeros, exact capacities, literal `%QZ`, decimal suffixes and overflow. Check prefix length, invalid input versus zero and overflow direction. Use exact-length decimal output without a terminator. |
| 02 | `add-byte-scanner` ([archived](../openspec/changes/archive/2026-12-19-add-byte-scanner/)) | 01 | [text-utilities](coverage.md#text-utilities) 15–24 | Return scanner errors at the failing cursor without a syntax callback or byte beyond the supplied range. Check lookahead, delimiter handling, quoted spans and line positions. |
| 03 | `add-resource-lifetime` ([archived](../openspec/changes/archive/2026-12-19-add-resource-lifetime/)) | 01 | [runtime-lifecycle](coverage.md#runtime-lifecycle) 1–8, 11–15 | Implement private lifetime handling for shared resources. Verify partial construction rollback, synchronous reverse cleanup including repeated registrations, fresh state, wrapped errors after teardown and one final release under contention. No thread registration, public reference counter or startup API. |
| 04 | `add-timer-scheduling` ([archived](../openspec/changes/archive/2026-12-19-add-timer-scheduling/)) | 03 | [timer-scheduling](coverage.md#timer-scheduling)<br>[runtime-lifecycle](coverage.md#runtime-lifecycle) 16–23 | Apply the [timer revisions](coverage.md#automatic-progress). Use [synctest and controlled deadlines](adr/0002-poll-and-lifetime.md#timer-tests) for zero delay, earlier-deadline wakeup, bounded batches and no early delivery. Pause a callback, cancel concurrently, then rearm with a different hold. Verify automatic delivery and shutdown. Distinguish no deadline from zero remaining delay. |
| 05 | `add-integrity-primitives` ([archived](../openspec/changes/archive/2026-12-19-add-integrity-primitives/)) | 01 | [integrity-utilities](coverage.md#integrity-utilities) | Use standard hashes, HMAC and Base64 without a new public package. Check known vectors, reset, key boundaries and sentinel bytes before the destination and after the returned count for encoding and decoding. Include oversized destinations, empty input, both padding lengths and full groups. |
| 06 | `add-address-values` ([archived](../openspec/changes/archive/2026-12-19-add-address-values/)) | 01 | [network-addresses](coverage.md#network-addresses) 1–23, 31–32 | Round-trip typed endpoints with family, port, zone and required flow metadata. Check non-terminated formatting, split versus full parse, ambiguous ports, wildcards and disabled IPv6 parsing independently of resolver support. |
| 07 | `add-host-lookup` ([archived](../openspec/changes/archive/2026-12-19-add-host-lookup/)) | 06 | [network-addresses](coverage.md#network-addresses) 24–30, 33–38 | Use `net.Resolver.LookupNetIP` with context. Check family conversion and cancellation with controlled results. Verify numeric loopback, capped results and retained host data. |
| 08 | `add-sip-uri` ([archived](../openspec/changes/archive/2026-12-19-add-sip-uri/)) | 02, 06 | [sip-uris](coverage.md#sip-uris) 1–13, 16–24 | Compare escaped components, TTL absence versus zero, port zero, invalid ranges, independent copies and concurrent use. Verify bounded URI rendering without a trailing sentinel. |
| 09 | `add-uri-forms` ([archived](../openspec/changes/archive/2026-12-19-add-uri-forms/)) | 08 | [sip-uris](coverage.md#sip-uris) 2 (additional URI forms), 14, 25–42 | Exercise local and global TEL identity, opaque values, display names, bracket scope and standalone failures. Test exact-capacity output and short destinations with errors. |
| 10 | `add-message-envelope` ([archived](../openspec/changes/archive/2026-12-19-add-message-envelope/)) | 09 | [sip-message-envelope](coverage.md#sip-message-envelope) 1–13, 15–17, 20–26, 35–38<br>[sip-header-fields](coverage.md#sip-header-fields) 39–42 | Parse, edit, clone and encode one `sip.Message` type. Read Content-Type/c, generate length and round-trip binary entities and repeated generic rows. Recover a bad row with diagnostics, reject bad starts, clone application bodies and check writes against the workspace bound without a terminator. |
| 11 | `add-sip-framing` ([archived](../openspec/changes/archive/2026-12-19-add-sip-framing/)) | 10 | [sip-message-envelope](coverage.md#sip-message-envelope) 27–34 | Benchmark contiguous frames. Split a stream at every byte and concatenate frames. Check compact length, missing or invalid values, UDP surplus and deficit, and emitted entity counts. |
| 12 | `add-routing-fields` ([archived](../openspec/changes/archive/2026-12-19-add-routing-fields/)) | 11 | [sip-header-fields](coverage.md#sip-header-fields) 5–24<br>[sip-uris](coverage.md#sip-uris) 15 | Preserve row spelling and order across mixed-case repeats. Check compact names, grouped addresses, duplicate singleton retention versus emission, wildcard Contact, Via port states, tags and CSeq. |
| 13 | `add-entity-fields` ([archived](../openspec/changes/archive/2026-12-19-add-entity-fields/)) | 11, 12 | [sip-header-fields](coverage.md#sip-header-fields) 1–4, 25–34<br>[sip-message-envelope](coverage.md#sip-message-envelope) 14, 18–19 | Distinguish empty and absent capability rows. Check typed recovery and separators, time bounds, duplicate media parameters, comparisons, copies and typed length consistency with the framer. Verify writer-local compact names and the 32-entry profile without allocating a full list for a short row. Check registry-based canonicalization of URI header aliases before field value comparison. |
| 14 | `add-multipart-bodies` ([archived](../openspec/changes/archive/2026-12-19-add-multipart-bodies/)) | 13 | [sip-multipart](coverage.md#sip-multipart) | Compare NextRawPart on encoded payloads. Verify exact delimiter lines, raw received spans, part order, defaults, Content-ID, nested copies, empty parts and failing writers. Parse immutable multipart input with no spare byte. Check raw spans and both standalone and envelope output. |

## Asynchronous I/O and secure streams

| ID | Proposed change | Needs | Handoff scope | Acceptance examples |
| --- | --- | --- | --- | --- |
| 15 | `add-transport-sockets` ([archived](../openspec/changes/archive/2026-12-19-add-transport-sockets/)) | 07 | [network-io](coverage.md#network-io) 1–9 | Keep socket helpers internal. Use local Go listeners and datagrams. Test port-zero binding, conflicts, mapped peers, empty packets, truncation detection, partial stream transfers and disabled TCP. Exclude native handle, option-level and would-block APIs. |
| 16 | `add-async-io` ([archived](../openspec/changes/archive/2026-12-19-add-async-io/)) | 04, 15 | [network-io](coverage.md#network-io) 10–20 | Compare immediate and asynchronous results using nonnegative counts and separate errors. Exercise failure, cancellation, retirement and per-registration serialization with barriers. Use injected completions only in tests. |
| 17 | `add-active-sockets` ([archived](../openspec/changes/archive/2026-12-19-add-active-sockets/)) | 13, 16 | [network-io](coverage.md#network-io) 21–35 | Drive suffix retention, EOF, repeated accept and whole sends. Check close from callback, suppression of ready UDP reads and pending-send cancellation. Compare [all three dispatch runs](#dispatch-experiment) before 21 or 23. Handle data plus EOF and a partial write plus error. Pass typed peer addresses without native lengths. |
| 21 | `add-secure-handshake` ([archived](../openspec/changes/archive/2026-12-19-add-secure-handshake/)) | 17 | [secure-sockets](coverage.md#secure-sockets) 1–18 | Test the [configurable TLS policy](architecture.md#transport-ownership) and [verification handoff](adr/0002-poll-and-lifetime.md#blocking-operations-and-verification) with a stalled hook, timeout, saturation and late decisions. Use `crypto/tls`, `crypto/x509` and local trust roots to test SAN, short wildcard rejection, independent SNI, trust failure, callback diagnostics before completion, veto and mutual authentication. Verify endpoint-owned deadlines, rejection of unsupported settings and configured versus negotiated values. |
| 22 | `add-secure-io` ([archived](../openspec/changes/archive/2026-12-19-add-secure-io/)) | 21 | [secure-sockets](coverage.md#secure-sockets) 19–28 | Verify listener independence, plaintext counts, pending operation identity, suffix continuation, terminal EOF and close before read or send completion. Implement orderly TLS close with `close_notify` alongside forced retirement. Distinguish the wire alert from API EOF in verification. |

## SIP endpoint and delivery

| ID | Proposed change | Needs | Handoff scope | Acceptance examples |
| --- | --- | --- | --- | --- |
| 23 | `add-endpoint-services` ([archived](../openspec/changes/archive/2026-12-19-add-endpoint-services/)) | 17 | [sip-endpoint](coverage.md#sip-endpoint) 1–12, 20–22<br>[runtime-lifecycle](coverage.md#runtime-lifecycle) 9–10<br>[sip-header-fields](coverage.md#sip-header-fields) 35–38 | Create two endpoints from independent configurations. Close one and keep the other running. Test rollback, repeated close, errors inspectable after shutdown, automatic progress, isolated frozen parser aliases, hook failure and ordered unload and exit. Exercise registration racing with traffic and shutdown. |
| 24 | `add-endpoint-messages` ([archived](../openspec/changes/archive/2026-12-19-add-endpoint-messages/)) | 23 | [sip-endpoint](coverage.md#sip-endpoint) 23–29 | Verify that `NewRequest` and `NewResponse` each return an owned `*SendContext` without sending. Check retain and release, input independence, identities, invalid target and header errors, Via and Record-Route order and deterministic stateless tags. Test ownership before submission. Exercise callback timing and admission at 25 and 32. |
| 25 | `add-loop-transport` ([archived](../openspec/changes/archive/2026-12-19-add-loop-transport/)) | 24 | [sip-transports](coverage.md#sip-transports) 1–3, 6, 20–25 | Register transport metadata and submit explicit sends. Verify rejected calls keep their handles and accepted calls transfer before inline completion. Reflect locally with independent receive and completion delays, discard and immediate or deferred failure. |
| 26 | `add-udp-dispatch` ([archived](../openspec/changes/archive/2026-12-19-add-udp-dispatch/)) | 25 | [sip-transports](coverage.md#sip-transports) 4, 7–12, 18–19<br>[sip-endpoint](coverage.md#sip-endpoint) 13–19 | Race buffer retention and release. Attach a socket and verify peer metadata, publication, ingress ordering, clone lifetime, manual resume, bare silence, transmit veto, selected destination and transport, encoded bytes after edits and held shutdown. Verify peer metadata uses typed values without native lengths and truncated packets never reach hooks. |
| 27 | `add-udp-restart` ([archived](../openspec/changes/archive/2026-12-19-add-udp-restart/)) | 26 | [sip-transports](coverage.md#sip-transports) 13–17 | Compare retained and replaced sockets, paused sends, receive overlap and publication after restart. |
| 28 | `add-tcp-transport` ([archived](../openspec/changes/archive/2026-12-19-add-tcp-transport/)) | 26 | [sip-transports](coverage.md#sip-transports) 26–39 | Measure pinned segment bytes. Exercise framing across reads, pending connects, stream reuse, selector precedence, bidirectional delivery, refusal, idle expiry, EOF and both shutdown modes. |
| 29 | `add-tls-transport` ([archived](../openspec/changes/archive/2026-12-19-add-tls-transport/)) | 22, 28 | [sip-transports](coverage.md#sip-transports) 5, 40–49 | Verify framed local TLS, queued send failure, peer plus name reuse, trust and client-certificate outcomes and shutdown while held. |
| 30 | `add-route-preparation` ([archived](../openspec/changes/archive/2026-12-19-add-route-preparation/)) | 29 | [sip-routing](coverage.md#sip-routing) 1–14, 29–36 | Inspect without mutation, restore strict routing twice, check attached transport suitability, SIPS protection and Via received, rport and maddr precedence. Reuse the input after capturing owned route data. Borrow a live transport only within a protected scope. |
| 31 | `add-sip-location` ([archived](../openspec/changes/archive/2026-12-19-add-sip-location/)) | 07, 30 | [sip-routing](coverage.md#sip-routing) 15–16, 24, 27–28 | Use `net.Resolver` for platform addresses. Verify inline literal and localhost results, family and port, no SRV or NAPTR, no SipForge DNS cache, application override including literals and reset. |
| 32 | `add-stateless-sends` ([archived](../openspec/changes/archive/2026-12-19-add-stateless-sends/)) | 31 | [sip-endpoint](coverage.md#sip-endpoint) 30–40 | Exchange OPTIONS locally. Check generated Via, same-socket reply, candidate changes and veto, retained access after inline success, caller ownership after TEL rejection and raw versus structured callbacks. Test distinct submission and completion errors, including inline failure after acceptance. |

## Transactions, authentication and dialogs

| ID | Proposed change | Needs | Handoff scope | Acceptance examples |
| --- | --- | --- | --- | --- |
| 33 | `add-transaction-index` ([archived](../openspec/changes/archive/2026-12-20-add-transaction-index/)) | 32 | [sip-non-invite-transactions](coverage.md#sip-non-invite-transactions) 1–11 | Register before send, match each direction and distinguish merged requests. Acquire holds atomically with lookup and race retirement. Keep lifetime under endpoint control. |
| 34 | `add-non-invite-transactions` ([archived](../openspec/changes/archive/2026-12-20-add-non-invite-transactions/)) | 33 | [sip-non-invite-transactions](coverage.md#sip-non-invite-transactions) 12–29 | Step UDP and TCP through provisional and final events, duplicates, E/F/J/K, independent TD, replay, timeout and RFC 4320 wire restrictions. |
| 35 | `add-stateful-requests` ([archived](../openspec/changes/archive/2026-12-20-add-stateful-requests/)) | 34 | [sip-non-invite-transactions](coverage.md#sip-non-invite-transactions) 30–36 | Use protected response access or an owned snapshot on return. Check one completion across 503 or silence failover, no extra convenience deadline, stable identity, new branch and suppression of retries after progress. |
| 36 | `add-digest-client` ([archived](../openspec/changes/archive/2026-12-20-add-digest-client/)) | 05, 35 | [sip-authentication](coverage.md#sip-authentication) 1–18, 20–22 | Test typed fields, algorithm profiles, realm ordering, proof vectors, nonce reuse, stale challenges and fresh transaction identity through a strict route. Verify the same enabled algorithm policy with TLS enabled and disabled. |
| 37 | `add-digest-server` ([archived](../openspec/changes/archive/2026-12-20-add-digest-server/)) | 36 | [sip-authentication](coverage.md#sip-authentication) 23–31 and server acceptance for 13 | Check offer ordering, lookup context, unavailable algorithms, proof errors and separate authorization with no automatic response. Reject unavailable algorithms before lookup under either transport configuration. |
| 38 | `add-auth-continuations` ([archived](../openspec/changes/archive/2026-12-20-add-auth-continuations/)) | 36 | [sip-authentication](coverage.md#sip-authentication) 32–33 | Resume a deferred challenge once, decline into normal processing or abandon without sending. Check lifetime across callback return. |
| 39 | `add-auth-profiles` ([archived](../openspec/changes/archive/2026-12-20-add-auth-profiles/)) | 36 | [sip-authentication](coverage.md#sip-authentication) 35–37 | Check both named Bearer roles, default and opted-in initial REGISTER, copied input and Digest renewal refusal. |
| 39b | `add-aka-profile` ([archived](../openspec/changes/archive/2026-12-20-add-aka-profile/)) | 36 | [sip-authentication](coverage.md#sip-authentication) 38–40 | Review backend provenance and licensing, then verify both AKA algorithms against independent conformance vectors and cover application callback failure. |
| 40 | `add-invite-client` ([archived](../openspec/changes/archive/2026-12-20-add-invite-client/)) | 34, 36 | [sip-invite-transactions](coverage.md#sip-invite-transactions) 1–11, 22 | Compare Calling and Proceeding deadlines. Check repeated non-success ACK with credentials, D retention and forked 2xx delivery until the original M deadline. |
| 41 | `add-invite-server` ([archived](../openspec/changes/archive/2026-12-20-add-invite-server/)) | 40 | [sip-invite-transactions](coverage.md#sip-invite-transactions) 12–21, 23–24 | Compare independent B, D and H with standard deadlines. Check Trying timing, failure replay, G/H/I and matching ACK. Verify Accepted absorbs duplicates until L and forwards owner-supplied successes. |
| 42 | `add-cancel-transaction` ([archived](../openspec/changes/archive/2026-12-20-add-cancel-transaction/)) | 41 | [sip-invite-transactions](coverage.md#sip-invite-transactions) 25–31 | Derive an independent request from the original INVITE, gate submission, replay CANCEL and distinguish 200 to CANCEL from the INVITE final. |
| 43 | `add-dialog-identity` ([archived](../openspec/changes/archive/2026-12-20-add-dialog-identity/)) | 42 | [sip-dialogs](coverage.md#sip-dialogs) 1–11, 23–24 | Test UAC and UAS tag orientation, fork lookup, early route replacement and retention by transactions and creation holds. |
| 44 | `add-dialog-usage` ([archived](../openspec/changes/archive/2026-12-20-add-dialog-usage/)) | 43 | [sip-dialogs](coverage.md#sip-dialogs) 12–20, 25–30 | Verify CSeq, caller ownership after dialog rejection, branch ACK, usage order, remote capabilities, route stability and bound UDP selection. |
| 45 | `add-forwarding-helpers` ([archived](../openspec/changes/archive/2026-12-20-add-forwarding-helpers/)) | 44 | [sip-dialogs](coverage.md#sip-dialogs) 31–38 | Verify independent copies, repeatable branches, zero Max-Forwards, grouped Via removal and forwarding eligibility including unmatched responses. |
| 46 | `add-registration-client` ([archived](../openspec/changes/archive/2026-12-20-add-registration-client/)) | 35, 38 | [sip-registration](coverage.md#sip-registration) 1–24<br>[sip-authentication](coverage.md#sip-authentication) 19, 34 | Check concurrent clients with distinct callback data, query and binding edits, CSeq, renewed identity, abandoned 401 and 423 retry, caller ownership on busy refusal, omitted versus zero expiry, callbacks, timeout and reserved sends across destruction. |
| 47 | `add-registration-refresh` ([archived](../openspec/changes/archive/2026-12-20-add-registration-refresh/)) | 46 | [sip-registration](coverage.md#sip-registration) 25–35 | Compare matched grants, refresh lead and cancellation. Check transport reporting and expose Service-Route without implicit installation. |

## INVITE sessions and signaling extensions

| ID | Proposed change | Needs | Handoff scope | Acceptance examples |
| --- | --- | --- | --- | --- |
| 48 | `add-session-descriptions` ([archived](../openspec/changes/archive/2026-12-20-add-session-descriptions/)) | 14, 44 | [sip-invite-sessions](coverage.md#sip-invite-sessions) 34–36 | Review Pion SDP and dependencies. Test both directions on actual entities, multipart choice and absent or malformed descriptions. |
| 49 | `add-invite-session` ([archived](../openspec/changes/archive/2026-12-20-add-invite-session/)) | 48 | [sip-invite-sessions](coverage.md#sip-invite-sessions) 1–10, 12, 19, 28–33, 37–38 | Drive both roles with early preview, offered and delayed answer, delegated or repeated ACK, content refusal, missing ACK on TCP and final reference release. Distinguish final and non-final session release and retain the terminal cause through inspection. |
| 50 | `add-session-termination` ([archived](../openspec/changes/archive/2026-12-20-add-session-termination/)) | 49 | [sip-invite-sessions](coverage.md#sip-invite-sessions) 13–18, 20–22 | Race cancellation with success, ACK before BYE, handle peer BYE, select and acknowledge forks independently and expire early branches on the original deadline. |
| 51 | `add-redirect-policy` ([archived](../openspec/changes/archive/2026-12-20-add-redirect-policy/)) | 50 | [sip-invite-sessions](coverage.md#sip-invite-sessions) 23–27 | Exercise ordered unique candidates, skip, deferred resume, stop, exhaustion and global failure with controlled responses. |
| 52 | `add-reinvite` ([archived](../openspec/changes/archive/2026-12-20-add-reinvite/)) | 50 | [sip-invite-sessions](coverage.md#sip-invite-sessions) 11, 39–50 | Check offerless and offered modification, overlap, 491 retry windows, cancellation before and after execution, missing ACK, updated Pion SDP in both directions and dialog loss. |
| 53 | `add-reliable-progress` ([archived](../openspec/changes/archive/2026-12-20-add-reliable-progress/)) | 52 | [sip-invite-extensions](coverage.md#sip-invite-extensions) 1–17, 54 | Check option admission, RSeq gaps, PRACK replay and timeout, final gating and full Pion offer and answer placement including subsequent exchanges. |
| 54 | `add-update` ([archived](../openspec/changes/archive/2026-12-20-add-update/)) | 53 | [sip-invite-extensions](coverage.md#sip-invite-extensions) 18–32, 55<br>[sip-dialogs](coverage.md#sip-dialogs) 21–22 | Exercise early and confirmed UPDATE, bodyless refresh, crossed offers, failure isolation, target commit and bidirectional SDP. |
| 55 | `add-session-timers` ([archived](../openspec/changes/archive/2026-12-20-add-session-timers/)) | 54 | [sip-invite-extensions](coverage.md#sip-invite-extensions) 33–53 | Verify refresher role, minimum correction, bounded 422 retries, half-interval refresh, fallback re-INVITE with SDP, expiry and cancellation. |
| 56 | `add-nat-publication` ([archived](../openspec/changes/archive/2026-12-20-add-nat-publication/)) | 27, 47 | [sip-nat-integration](coverage.md#sip-nat-integration) 1–5 | Supply an external mapping, restart UDP and compare published Via, actual peer, independent Contact and registration observations. |
| 57 | `add-ice-descriptions` ([archived](../openspec/changes/archive/2026-12-20-add-ice-descriptions/)) | 55, 56 | [sip-nat-integration](coverage.md#sip-nat-integration) 6–9 | Round-trip full Pion documents with external media data. Check per-media credentials, restart, non-ICE fallback and mismatch handling. |
| 58 | `add-trickle-negotiation` ([archived](../openspec/changes/archive/2026-12-20-add-trickle-negotiation/)) | 57 | [sip-nat-integration](coverage.md#sip-nat-integration) 10–15 | Test directional willingness, required options, and Recv-Info consistency. |
| 59 | `add-trickle-info` ([archived](../openspec/changes/archive/2026-12-20-add-trickle-info/)) | 58 | [sip-nat-integration](coverage.md#sip-nat-integration) 16–31<br>[sip-invite-extensions](coverage.md#sip-invite-extensions) 56 | Verify early branch gates, preview replay, package framing, fragment generation, cumulative order, one pending INFO per agent, replay, end markers and scheduled Pion re-INVITE with and without trickling. |

## Event usages and messaging

| ID | Proposed change | Needs | Handoff scope | Acceptance examples |
| --- | --- | --- | --- | --- |
| 60 | `add-xml-tree` ([archived](../openspec/changes/archive/2026-12-20-add-xml-tree/)) | 02 | [xml-utilities](coverage.md#xml-utilities) | Compare decoded XML tokens with borrowed source text for numeric references. Test ordered children and attributes, lookup, clone independence, parse errors and bounded output. |
| 61 | `add-event-packages` ([archived](../openspec/changes/archive/2026-12-20-add-event-packages/)) | 44 | [sip-event-subscriptions](coverage.md#sip-event-subscriptions) 1–4, 6, 8–9 | Register packages and reject duplicates, check Event presence and identity, media policy, and subscriber preparation. Distinguish omitted intervals from zero and keep registered data independent of inputs. |
| 62 | `add-subscriber` ([archived](../openspec/changes/archive/2026-12-20-add-subscriber/)) | 61, 38 | [sip-event-subscriptions](coverage.md#sip-event-subscriptions) 11–28, 45–46 | Reverse response and NOTIFY order, test Timer N, independent branches, GRUU, refresh, fetch, cancellation, rejection and unsubscribe waits. |
| 63 | `add-notifier` ([archived](../openspec/changes/archive/2026-12-20-add-notifier/)) | 62 | [sip-event-subscriptions](coverage.md#sip-event-subscriptions) 5, 7, 10, 29–44, 48 | Verify expiry selection, minimums, acceptance, refresh confirmation, terminal NOTIFY, timeout override, GRUU sharing refusal, mandatory removal, retained context and shared-dialog survival. |
| 64 | `add-publication-client` ([archived](../openspec/changes/archive/2026-12-20-add-publication-client/)) | 38, 61 | [sip-event-publication](coverage.md#sip-event-publication) 1–21 | Check conditional creation, replacement, refresh and removal, entity tag expiry, dispatch-time conditions, incomplete success and failed preconditions. |
| 65 | `add-publication-lifecycle` ([archived](../openspec/changes/archive/2026-12-20-add-publication-lifecycle/)) | 64 | [sip-event-publication](coverage.md#sip-event-publication) 22–36 | Test caller ownership on busy refusal and transfer on queue admission. Verify queue order, caller correlation, suppressed callbacks after destruction, absent versus zero renewal, short grants, challenge continuation and timeout. |
| 66 | `add-presence-documents` ([archived](../openspec/changes/archive/2026-12-20-add-presence-documents/)) | 60, 65 | [sip-presence](coverage.md#sip-presence) 23–33, 49–51 | Validate PIDF namespaces, wire order, projection, borrowed timestamp, tuple identity across PUBLISH and bodyless renewal. |
| 67 | `add-presence-profiles` ([archived](../openspec/changes/archive/2026-12-20-add-presence-profiles/)) | 66 | [sip-presence](coverage.md#sip-presence) 34–48 | Check optional XPIDF operations separately from PIDF, RPID vocabulary, note precedence and independent records. |
| 68 | `add-presence-package` ([archived](../openspec/changes/archive/2026-12-20-add-presence-package/)) | 14, 63, 67 | [sip-presence](coverage.md#sip-presence) 1–22 | Test weighted media selection, multipart input, candidate visibility, acceptance-only commit, retained snapshots and notifier defaults. |
| 69 | `add-dialog-events` ([archived](../openspec/changes/archive/2026-12-20-add-dialog-events/)) | 60, 63, 68 | [sip-dialog-events](coverage.md#sip-dialog-events) | Compare first-dialog projection with coherent full and partial views. Verify version checks, commit on acceptance and application-composed output. Parse exact-size dialog-info XML without an extra writable byte. |
| 70 | `add-message-waiting` ([archived](../openspec/changes/archive/2026-12-20-add-message-waiting/)) | 63, 68, 69 | [sip-message-waiting](coverage.md#sip-message-waiting)<br>[sip-event-subscriptions](coverage.md#sip-event-subscriptions) 47 | Verify raw delivery, unsolicited dispatch, summary reuse and replacement, terminal behavior and branch counts across all three event packages. |
| 71 | `add-composition-bodies` ([archived](../openspec/changes/archive/2026-12-20-add-composition-bodies/)) | 13, 60 | [sip-message-composition](coverage.md#sip-message-composition) | Validate XML sequence, escaping, optional fields, extension tolerance, invalid input, result lifetime and bounded output without sending. |
| 72 | `add-message-exchanges` ([archived](../openspec/changes/archive/2026-12-20-add-message-exchanges/)) | 44, 71 | [sip-message-requests](coverage.md#sip-message-requests) | Test independent and in-dialog MESSAGE, bare endpoint versus registered handling, duplicate suppression, status interpretation and application size and expiry policy. |

## Cross-cutting observability

Change 78 is a Go-only architectural requirement with no handoff source rows. Schedule it after 73 is approved and archived, in its own OpenSpec session. It instruments the existing core boundaries and establishes the logging contract for subsequent changes. Later protocol changes must apply [ADR 0003](adr/0003-structured-logging.md) to their new lifecycle, failure, overload and state-transition boundaries. Record implementation evidence in the [Go-only coverage section](coverage.md#go-only-cross-cutting-requirements).

| ID | Proposed change | Needs | Scope | Acceptance examples |
| --- | --- | --- | --- | --- |
| 78 | `add-structured-logging` ([archived](../openspec/changes/archive/2026-12-27-add-structured-logging/)) | 73 | [Structured logging and optional adapters](adr/0003-structured-logging.md) | Add the internal facade, root adapter SPI, separate Zap and Zerolog modules and adapter-owned OpenTelemetry trace extraction. Keep zero configuration silent. With `GOWORK=off`, prove an external root-only client has no Zap, Zerolog or OpenTelemetry in its module list, package dependencies or binary; each adapter import adds only its selected logger plus the common OTel Trace API. Compare JSON event semantics and all level filters, valid/invalid/child/async trace context, writer failure and ownership, endpoint isolation and close. Run real UDP and TCP/TLS flows with secret canaries. Benchmark disabled and filtered paths, run root and nested-module checks, and complete dependency review. |

## Transfer and recording

| ID | Proposed change | Needs | Handoff scope | Acceptance examples |
| --- | --- | --- | --- | --- |
| 73 | `add-refer` ([archived](../openspec/changes/archive/2026-12-27-add-refer/)) | 50, 63 | [sip-transfer](coverage.md#sip-transfer) 1–23, 38 | Check Refer-To cardinality, Target-Dialog, acceptance separate from action, implicit branches, sipfrag, rate control and rejection of unmatched SUBSCRIBE. |
| 74 | `add-replaces` ([archived](../openspec/changes/archive/2026-12-27-add-replaces/)) | 73, 78 | [sip-transfer](coverage.md#sip-transfer) 24–37 | Test tag orientation, early and terminated eligibility, guarded lookup, URI mapping and application authorization before replacement. |
| 75 | `add-recording-dialog` ([archived](../openspec/changes/archive/2026-12-27-add-recording-dialog/)) | 54, 60, 78 | [sip-session-recording](coverage.md#sip-session-recording) 1–19, 34 | Verify separate SRC and SRS roles, offerless versus zero media, labels, Pion round trips, corrected MIME output, legacy input and mutual TLS. |
| 76 | `add-recording-updates` ([archived](../openspec/changes/archive/2026-12-27-add-recording-updates/)) | 75 | [sip-session-recording](coverage.md#sip-session-recording) 20–33 | Check metadata identity and lifetime, partial snapshots, UPDATE and re-INVITE handling, replay, rejection and snapshot recovery. |

## Configured DNS

These requirements remain in scope. Schedule this track independently once its prerequisites are available. Only explicitly configured deployments need these resources. See [name resolution](architecture.md#name-resolution) for the limits of the standard API. Test with controlled local peers and system fallback disabled.

| ID | Proposed change | Needs | Handoff scope | Acceptance examples |
| --- | --- | --- | --- | --- |
| 18 | `add-dns-packets` ([archived](../openspec/changes/archive/2026-12-27-add-dns-packets/)) | 07 | [dns-messages](coverage.md#dns-messages) | Evaluate existing codecs against the packet and ownership requirements before custom work. Compare question bytes, decode compressed names, opaque records and flags, reject truncation and verify independent copies and bounded CNAME extraction. |
| 19 | `add-configured-dns` ([archived](../openspec/changes/archive/2026-12-27-add-configured-dns/)) | 16, 18 | [dns-resolution](coverage.md#dns-resolution) 1–18 | Reuse `net` for datagrams. Use local UDP peers and a controlled clock for reply correlation, retry, probing, shared requests, cache expiry, inline hits, reset, cancel and destroy. Verify resolver-owned query memory and independent subscriber cancellation with optional synchronous notification. |
| 20 | `add-service-resolution` ([archived](../openspec/changes/archive/2026-12-27-add-service-resolution/)) | 19 | [dns-resolution](coverage.md#dns-resolution) 19–26 | Test SRV priority, Additional data, family selection, sole root, NXDOMAIN versus empty answer, unresolved targets and cancellation. Use typed operation identities and no caller allocation context. |
| 77 | `add-configured-sip-location` ([archived](../openspec/changes/archive/2026-12-27-add-configured-sip-location/)) | 20, 31 | [sip-routing](coverage.md#sip-routing) 17–23, 25–26 | Capture local queries. Verify no NAPTR, exactly the selected SRV owner even when NAPTR would prefer another transport, explicit-port bypass, target ordering, family choice, fallback and failed targets. Verify inline literal, platform and cache completion versus automatic cold lookup, with exactly one result per token. |

## Final verification corrections

- [isolate-native-dns-diagnostics](../openspec/changes/archive/2026-12-27-isolate-native-dns-diagnostics/) addresses the final integration finding across the configured DNS client, SIP location and structured logging. It preserves native transaction progress while configured DNS diagnostics wait for their writer.

## Domain package refactoring

The maintainer approved public domain packages and the associated Go API
migration in [ADR 0004](adr/0004-domain-packages.md). Each extraction owns its
call-site and documentation migration. Carry forward all applicable handoff
acceptance, including concurrency and [structured logging](adr/0003-structured-logging.md).
These changes add Go architecture coverage without adding new SIP profiles.
For this behavior-preserving refactor, the maintainer waived separate review.
The verification, traceability and OpenSpec gates still apply.

| ID | Change | Needs | Scope | Acceptance |
| --- | --- | --- | --- | --- |
| 79 | `define-package-boundaries` ([archived](../openspec/changes/archive/2026-12-27-define-package-boundaries/)) | 77, 78 and the final integration correction | Record approved package boundaries and migration sequence | Review the dependency graph against actual auth, registration, transport, dialog and transaction ownership. |
| 80 | `extract-auth-package` ([archived](../openspec/changes/archive/2026-12-27-extract-auth-package/)) | 79 | Digest, AKA and Bearer ownership | Verify standalone auth and preserve challenged request and verification through endpoint integration. |
| 80b | `migrate-auth-api` ([archived](../openspec/changes/archive/2026-12-27-migrate-auth-api/)) | 80 | Complete migration of endpoint, registration and usage call sites | Verify challenge continuation and migrate registration and event consumers to the auth package and SendContext methods. Deprecate the previous root Digest client entry points for removal in 86. |
| 81 | `extract-routing-package` ([archived](../openspec/changes/archive/2026-12-27-extract-routing-package/)) | 80b | Next-hop, URI and Via routing, and transport metadata | Verify strict and loose route planning, response target precedence, SIPS identity and independence from endpoint state. |
| 81b | `extract-location-policy` ([archived](../openspec/changes/archive/2026-12-27-extract-location-policy/)) | 81 | Numeric, platform and configured DNS location policy | Verify resolver selection, configured DNS, SIPS identity, callback timing and diagnostics. |
| 82 | `extract-registration-package` ([archived](../openspec/changes/archive/2026-12-27-extract-registration-package/)) | 81b | Registration ownership and public client API | Verify accepted sends, retries, renewal, binding grants and retained transport cleanup. Use endpoint capabilities for guarded sends, shared scheduling and binding pins through the migration. |
| 83a | `extract-transport-policy` ([archived](../openspec/changes/archive/2026-12-27-extract-transport-policy/)) | 82 | TLS policy, datagram socket preparation and stream framing | Verify socket ownership, identity validation, frame extent and endpoint compatibility. |
| 83b | `extract-transport-listeners` ([archived](../openspec/changes/archive/2026-12-27-extract-transport-listeners/)) | 83a | Public TCP and TLS listeners and native accept-loop ownership | Preserve close, publication, factory withdrawal, accepted transport independence, and TLS admission and reporting. |
| 83 | `extract-transport-package` ([archived](../openspec/changes/archive/2026-12-27-extract-transport-package/)) | 83b | Native UDP binding and stream input ownership, endpoint send handle integration | Verify UDP restart, TCP and TLS ingress, frame growth, transport withdrawal and close. |
| 84a | `extract-transaction-policy` ([archived](../openspec/changes/archive/2026-12-27-extract-transaction-policy/)) | 83 | Transaction wire keys, role, and timer profiles | Verify SIP key normalization, ACK correlation, compact headers and timer defaults without an endpoint. |
| 85a | `extract-dialog-policy` ([archived](../openspec/changes/archive/2026-12-27-extract-dialog-policy/)) | 84a | Dialog identity, snapshots and route set policy | Verify owned snapshots, tag orientation and client/server route order. This step uses wire keys without depending on the transaction event implementation. |
| 84 | `extract-transaction-package` ([archived](../openspec/changes/archive/2026-12-27-extract-transaction-package/)) | 84a | Transaction ownership and dispatch | Verify duplicate handling, cancellation, ACK, timer ownership, lane order and shutdown. |
| 85 | `extract-dialog-package` ([archived](../openspec/changes/archive/2026-12-27-extract-dialog-package/)) | 84, 85a | Dialog API, usages and replacement | Verify fork admission, atomic dialog attachment, sequence and route state, retirement, and cross-package INVITE and event flows. |
| 86 | `simplify-endpoint-api` ([archived](../openspec/changes/archive/2026-12-27-simplify-endpoint-api/)) | 85 | Root composition and public API migration closure | Remove obsolete transition entry points, verify request and response forwarding, and compile migration examples. |
| 87 | `verify-package-architecture` ([archived](../openspec/changes/archive/2026-12-27-verify-package-architecture/)) | 86 | Whole library verification | Check import direction and root ownership, run the ordinary and race suites and validate handoff traceability and adapter isolation. |
| 88 | `consolidate-endpoint-signaling` ([archived](../openspec/changes/archive/2026-12-27-consolidate-endpoint-signaling/)) | 87 | Remaining transaction and dialog code in the repository root | Move standalone SIP message handling into dialog, use transaction policy directly, and group endpoint-only lifetime, dispatch and send adapters. Recheck ACK, INVITE retry, event, Replaces and retirement behavior. |

## Endpoint service refactoring

[ADR 0005](adr/0005-endpoint-services.md) records the approved target.
Each change owns its placement, call-site migration and acceptance
evidence. The maintainer waived separate review for this refactoring run.

| ID | Change | Needs | Scope and acceptance | Status |
| --- | --- | --- | --- | --- |
| 89 | `define-endpoint-service-boundaries` ([archived](../openspec/changes/archive/2026-12-27-define-endpoint-service-boundaries/)) | 88 | Record service ownership, import direction, root entry point and migration sequence. | Archived |
| 90 | `extract-lifetime-services` ([archived](../openspec/changes/archive/2026-12-27-extract-lifetime-services/)) | 89 | Move retained references, cleanup and metadata tracking to a private lifetime service. Verify guard order, final release and diagnostics. | Archived |
| 91 | `extract-timer-scheduler` ([archived](../openspec/changes/archive/2026-12-27-extract-timer-scheduler/)) | 90 | Move scheduling and entries into a private scheduler. Verify bounded workers, cancellation, rearm, retirement and shutdown. | Archived |
| 92 | `extract-network-services` ([archived](../openspec/changes/archive/2026-12-27-extract-network-services/)) | 89 | Move address handling and host lookup behind the network boundary. Verify address families, context cancellation and error identity. | Archived |
| 93 | `extract-frame-ownership` ([archived](../openspec/changes/archive/2026-12-27-extract-frame-ownership/)) | 90 | Move frame retention, shared storage accounting and quota accounting. Verify counted bytes and release after endpoint close. | Archived |
| 93a | `introduce-endpoint-package` ([archived](../openspec/changes/archive/2026-12-27-introduce-endpoint-package/)) | 93 | Move composition and its private integration to the endpoint package. Preserve the root entry point during subsequent service extractions. | Archived |
| 94a | `extract-transport-runtime` ([archived](../openspec/changes/archive/2026-12-27-extract-transport-runtime/)) | 93a | Move the transport index and stream send lane. Verify reuse order, socket pins and queue claims under the shared admission lock. | Archived |
| 94 | `complete-transport-extraction` ([archived](../openspec/changes/archive/2026-12-27-complete-transport-extraction/)) | 94a | Move live transport services, registry, acquisition, UDP, TCP, TLS and loop. Verify admission, socket generations, callbacks, backpressure and close. | Archived |
| 95 | `complete-routing-extraction` ([archived](../openspec/changes/archive/2026-12-27-complete-routing-extraction/)) | 92, 94 | Move location operations and remaining route preparation. Verify inline completion, DNS, cancellation and strict route restoration. | Archived |
| 96 | `extract-forwarding-package` ([archived](../openspec/changes/archive/2026-12-27-extract-forwarding-package/)) | 95 | Move message projection and upstream identity policy. Verify SIPS, hop limits and live upstream matching. | Archived |
| 97 | `extract-signaling-package` ([archived](../openspec/changes/archive/2026-12-27-extract-signaling-package/)) | 94–96 | Move stateful and stateless delivery, including candidate and completion handling. Verify failover, inline results and send ownership. | Archived |
| 98 | `complete-transaction-extraction` ([archived](../openspec/changes/archive/2026-12-27-complete-transaction-extraction/)) | 91, 94, 97 | Move remaining transaction engines. Verify lane order, CANCEL, ACK, replay and retirement. | Archived |
| 99 | `complete-dialog-extraction` ([archived](../openspec/changes/archive/2026-12-27-complete-dialog-extraction/)) | 98 | Move remaining dialog operations. Verify joint admission, forks, target refresh and usage callbacks. | Archived |
| 100 | `extract-endpoint-composition` ([archived](../openspec/changes/archive/2026-12-27-extract-endpoint-composition/)) | 93a, 94–99 | Finalize composition after extracting the domain services. Verify startup, shutdown and reentrant callbacks. | Archived |
| 101 | `relocate-integration-tests` ([archived](../openspec/changes/archive/2026-12-27-relocate-integration-tests/)) | 100 | Move public end-to-end tests, reuse fixtures and verify unchanged acceptance coverage. | Archived |
| 102 | `simplify-root-facade` ([archived](../openspec/changes/archive/2026-12-27-simplify-root-facade/)) | 100–101 | Retain construction and useful public entry points. Compile examples and update migration documentation. | Archived |
| 103 | `verify-service-boundaries` ([archived](../openspec/changes/archive/2026-12-27-verify-service-boundaries/)) | 102 | Verify acyclic imports, adapter isolation, root layout, test suites and handoff traceability. | Archived |

## Core diagnostics

[improve-core-logging](../openspec/changes/archive/2026-12-28-improve-core-logging/) builds on
change 78 and the endpoint service extraction. Gate Debug work before
preparing fields and snapshots, then cover missing transport, stateless,
transaction and dialog decisions under [ADR 0003](adr/0003-structured-logging.md).
Run tests, race tests, vet, build and lint for all three modules.
See [Go-only coverage](coverage.md#go-only-cross-cutting-requirements) for status.

## Go repository identity

[rename-go-module](../openspec/changes/archive/2026-12-28-rename-go-module/) migrated the root and optional logging adapter module paths to
`github.com/sipforge/sipforge-go`. The change is archived after maintainer
approval. The SIP handoff mapping is unchanged.

## SIP WebSocket

| ID | Change | Needs | Scope and acceptance | Status |
| --- | --- | --- | --- | --- |
| 104 | [add-sip-websocket-transport](../openspec/changes/archive/2027-01-02-add-sip-websocket-transport/) | 103 | [RFC 7118 client and server](coverage.md#sip-websocket-extension). Verify transport selection, message boundaries, authentication, directed replies and shutdown in both roles. | Archived |

## Performance investigation

| ID | Change | Needs | Scope and acceptance | Status |
| --- | --- | --- | --- | --- |
| 105 | [add-performance-load-harness](../openspec/changes/archive/2027-01-02-add-performance-load-harness/) | 104 | [Measurement design](../openspec/changes/archive/2027-01-02-add-performance-load-harness/design.md). Measure public endpoint workloads across roles, transports, capacity and CPU configurations. Capture local profiles and publish reproducible baseline evidence. [Runbook](performance.md) and [baseline](../openspec/changes/archive/2027-01-02-add-performance-load-harness/evidence.md). | Archived |


### Approved performance follow-up

The maintainer approved the production optimization order below. Use the
archived [baseline](../openspec/changes/archive/2027-01-02-add-performance-load-harness/evidence.md) as the reference for matched
comparisons.

| ID | Proposed change | Needs | Scope and acceptance | Status |
| --- | --- | --- | --- | --- |
| 106 | [optimize-udp-send-admission](../openspec/changes/archive/2027-01-02-optimize-udp-send-admission/) | 105 | Address the confirmed concurrent UDP write admission bottleneck. Preserve counted delivery, ownership, cancellation, inline completion, backpressure and shutdown contracts. Reproduce the occupied-direction errors before and after the change and measure throughput, CPU and allocation cost. | Archived |
| 107 | [optimize-sip-message-allocations](../openspec/changes/archive/2027-01-02-optimize-sip-message-allocations/) | 106 | Reduce allocations in request and response preparation, including ordered header storage, cloning and temporary fields. Preserve independent ownership, parsing semantics and wire bytes. Compare component benchmarks and end-to-end SIP profiles. | Archived |
| 108 | [add-parallel-load-generators](../openspec/changes/archive/2027-01-02-add-parallel-load-generators/) | 105 | Extend the harness to distribute offered traffic across multiple independently paced local generator processes and persistent TCP connections. Measure each generator's arrivals, misses, CPU and outcomes, aggregate complete cohort accounting, and repeat TCP capacity sweeps with demonstrated generator headroom. | Archived |

The measurement extension is independent of the production optimization
sequence. Complete it before making a claim about the target's TCP saturation
point. Compare one TCP connection, multiple connections on one endpoint,
and multiple endpoints with a fixed aggregate target resource budget. Start
with 1, 2 and 4 generator processes, and increase within host limits as
needed. Preserve the single-generator baseline as a control.
