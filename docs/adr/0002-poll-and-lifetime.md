# ADR 0002. Let Go drive I/O and timers and serialize related SIP events

**Approved** · [Runtime](../../handoff/openspec/specs/runtime-lifecycle/spec.md) · [Timers](../../handoff/openspec/specs/timer-scheduling/spec.md) · [Endpoint](../../handoff/openspec/specs/sip-endpoint/spec.md) · [I/O](../../handoff/openspec/specs/network-io/spec.md)

## Decision

A live endpoint owns its services and drives progress until shutdown. Applications configure transports and callbacks through the endpoint API. See the [Go contract](../go-requirements.md#omit-host-thread-bookkeeping) and [coverage mapping](../coverage.md#automatic-progress).

Use Go's `net` operations, goroutines and timers. Keep protocol ordering local to the state that requires it. No single goroutine runs all SIP callbacks, timers and I/O completions. A slow hook for one call must leave capacity for unrelated work when other workers are available.

### Owners and bounds

| Owner | Execution and lifetime |
| --- | --- |
| Listener or UDP socket | Start a blocking accept or receive loop when enabled. Bound accepted connections and receive buffers. Closing the owned socket interrupts the loop. Retire a paused generation before restart. |
| TCP or TLS connection | One reader frames the stream in order. Serialize writes so frames cannot interleave. Bound pending bytes and operations. Pause reads under pressure within a deadline. Interrupt blocked I/O on shutdown. |
| Transaction, dialog or usage | Own state, pending events, timers and completion rights. Serialize updates and ordered notifications for that owner. Idle objects keep state without a parked goroutine or a preallocated channel per object. |
| Endpoint | Bound workers, queued work, timer entries and memory. Own registration, worker termination and teardown. Start resources on demand and unwind partial startup on error. |

Create endpoints with `NewEndpoint(cfg Config)`. Use ordinary goroutines without host-thread identity, registration, a public runtime or a startup counter. Keep service cleanup local to each owner. Closing one endpoint cannot invalidate another endpoint's services. Caller-supplied providers remain caller-owned.

Transfer a frame reference and its [byte charge](0001-shared-buffers.md#storage-and-quotas) into queued work. Release internal holds after delivery, cancellation or rejection. A rejected send leaves the caller's reference untouched. Borrow for synchronous hooks. Never create an unbounded goroutine per packet, timer or callback. On overload drop whole excess datagrams under the configured policy, apply stream backpressure, or refuse new local submissions. Reserve capacity for admitted completions and teardown.

### Progress and ordering

* Publish modules after load and start succeed. Preserve stream frame order at admission and hook order within a message. Take a stable module list for each traversal. Let in-flight calls finish before unloading. Hooks serving different owners may overlap.
* Route related events to their state owner. A short critical section claims a ready owner once. A bounded worker handles pending events in order, then yields after a finite batch if others are ready. Keep at most one active handler per owner. Store pending work only when needed. Measure contention and fairness in [17](../roadmap.md#dispatch-experiment).
* Match duplicates to the existing transaction before admitting new work. Serialize dialog updates across transactions sharing that dialog. Pass results between owners without holding two state locks or waiting for another handler to call back. Resolve terminal races once at the owner and reject stale generations. Preserve response-before-state order and applicable retransmission windows.
* Acquire owned handles during registry lookup under the same protection used for retirement. Permit borrowing only inside a protected callback or guard. A retained handle can outlive registry membership. Use independent snapshots for inspection without extending lifetime.
* Invoke application code outside shared locks. Allow callback-initiated replies, timer rearming and active socket close. Preserve [required inline results](../architecture.md#callback-timing) on the submitting path. Commit acceptance and transfer one prepared reference first. Report post-admission failures as completions. Do not queue a synchronous operation behind its own callback. Internal socket registrations retain their concurrency policy and whole-data sends serialize callbacks for that registration.

### Deadlines

Use monotonic deadlines. Use standard timers directly for isolated waits. Where ordered timer entries and earliest-deadline queries are required, use a bounded deadline heap and a resettable `time.Timer` for the next expiry. Wake the waiting scheduler when the earliest deadline changes. It only makes due work ready and never runs application hooks. Block while idle. There is no periodic scan or application tick.

Make a due occurrence eligible once, in deadline order. Cancellation can still suppress a queued expiry until its owner claims delivery. At that point mark the entry inactive, invoke the callback and release its hold on return. A rearm has its own generation and hold. Zero delay becomes eligible asynchronously without recursive delivery. Distinct owners may finish in a different order. A delayed handler cannot move the original protocol deadline.

### Blocking operations and verification

The endpoint owns connection and handshake timeouts. Bound simultaneous connects and handshakes before starting them. Propagate operation cancellation and deadlines. Keep successful [platform lookups](../architecture.md#name-resolution) inline as required by SIP routing 25. A blocking lookup occupies its caller without holding shared locks. Run configured cold DNS exchanges under their own owner.

For the [verification callback](../../handoff/openspec/specs/secure-sockets/spec.md#L243), expose a bounded snapshot of the state supplied by [tls.Config.VerifyConnection](https://pkg.go.dev/crypto/tls#Config) with the socket identity and local role. Earlier verification failures travel through the handshake error path. Permit queries against the snapshot without reentering the handshaking connection.

Keep the decision local to the handshake. Invoke the hook outside shared locks with bounded concurrency. If the handshake must stop waiting on timeout or close, use an independently cancellable wait for a single buffered reply. Ignore late replies and preserve one terminal outcome. A veto aborts negotiation. A hook that has already started must return before its resources can be reclaimed. Keep it charged against the worker limit until then.

### Timer tests

Use [testing/synctest](https://pkg.go.dev/testing/synctest), available in [Go 1.25](https://go.dev/doc/go1.25#testing-synctest), for timer, cancellation and rearm tests with in-memory events. Use `synctest.Wait` to reach quiescence and assert state on either side of a deadline. Use an explicit time argument for scheduler tests that must jump past several deadlines in one step. Avoid a public clock abstraction. Real socket I/O does not durably block a synctest bubble. Run local UDP and TLS integration tests separately with bounded deadlines and barriers. Use real monotonic time for load measurements.

### Termination

Canceling an operation retires its outstanding local work. A SIP CANCEL, unsubscribe, BYE or deregistration requires the relevant protocol operation. Resolve competing terminal events at the owning state transition. Only the winner reports completion.

Call endpoint close outside callbacks. Stop admission, cancel pending waits, interrupt owned I/O and stop new timer delivery. Keep workers available while retiring active usages, transactions and timers and draining required completions. Wait for in-flight hooks and join workers before destroying their services. Stop remaining modules in reverse receive order, then unload in that order. Run service cleanup synchronously in reverse registration order, once per registration. Invoke endpoint exits in registration order with services unavailable. Recreating an endpoint starts with empty registries. Returned errors remain inspectable after close. Repeated close after completion returns the original result. Never wait for an application-held frame to return to a closed pool.

Graceful transport withdrawal preserves existing holds. Forced shutdown ends I/O while retained identity remains guarded until release. Distinguish suppression of an undispatched read from synchronous cancellation of a pending active or secure send on non-racing close. The application must release retained service handles before final endpoint destruction. A quiescence failure must identify outstanding work and permit retry without repeating completed callbacks.

## Alternatives and consequences

Caller-driven polling makes deadlines depend on application scheduling. Moving the same loop into one goroutine still lets one slow callback stall an entire endpoint. One goroutine per transaction adds idle memory and makes shutdown cost scale with transaction count. The proposed design spends concurrency on active work and admitted connections. It requires concurrency-safe application modules, explicit ordering across owners and tests for starvation, overload and termination. Revisit internal scheduling with measurements while keeping the application independent of progress.

## Dispatch experiment

Change 17 compared a single shared worker, a bounded worker pool with owner-local ordering, and two endpoints sharing the same aggregate worker and frame budgets. A 20 ms barrier held one owner. The single-worker control delivered both unrelated events after release. With bounded pools, unrelated OPTIONS responses arrived within 29–193 µs and independent timers within 21–168 µs before release. At 500 SIP frames/s, the bounded variants met the 50 ms trial p99 budgets for queue and timer delay. All shapes refused excess burst work and drained charged frames to zero. [Trial methods and measurements](../../openspec/changes/archive/2026-12-19-add-active-sockets/dispatch-experiment.md).

Use the owner-local ordering and bounded shared workers exercised by B for endpoint scheduling. The experiment exercised two and four workers and several finite batch sizes. Carry this configuration range into the endpoint and transaction checks. Review the endpoint lifecycle and callback limits before exporting configuration. Repeat the test-only results on the actual transaction and session paths in changes 33–35 and 49–50.
