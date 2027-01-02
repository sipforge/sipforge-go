# Design

## Context

The [proposal](proposal.md) adds a measurement contract alongside the existing [verification strategy](../../../../docs/architecture.md#verification). The [dispatch benchmark](../../../../integration/dispatch/workload_test.go#L545) measures frame events in a test dispatcher. The [transaction benchmark](../../../../integration/transaction/index_bench_test.go#L12) measures lookup and registration. Neither rate describes completed calls on a socket.

The following contracts supply workload checks. Only the [measurement requirements](specs/sip-load-measurement/spec.md) are new. Record them in the [Go-only coverage section](../../../../docs/coverage.md#go-only-cross-cutting-requirements) without changing handoff counts.

| Workload | Applicable baseline |
| --- | --- |
| OPTIONS and streams | [SIP datagram isolation and SIP stream boundaries](../../../../handoff/openspec/specs/sip-transports/spec.md#L45), [WS/WSS mapping for change 104](../../../../docs/coverage.md#sip-websocket-extension) |
| Loss and recovery | [Unreliable client retransmissions](../../../../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L136), [Client completion retention](../../../../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L194), [Server completion retention](../../../../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L292) |
| Call setup and teardown | [Client dialog creation](../../../../handoff/openspec/specs/sip-dialogs/spec.md#L18), [Initial server progress and acceptance](../../../../handoff/openspec/specs/sip-invite-sessions/spec.md#L100), [Peer established session end](../../../../handoff/openspec/specs/sip-invite-sessions/spec.md#L240) |
| Maintained registrations | [Registration authentication retry](../../../../handoff/openspec/specs/sip-registration/spec.md#L159), [Automatic registration refresh](../../../../handoff/openspec/specs/sip-registration/spec.md#L300) |
| Ownership and deadlines | [ADR 0001](../../../../docs/adr/0001-shared-buffers.md#acceptance) and [ADR 0002](../../../../docs/adr/0002-poll-and-lifetime.md#decision) govern shared storage, automatic progress and expiry |

## Goals / Non-Goals

Measure a repeatable operating range under stated host and workload constraints. Keep baseline collection independent of optimization decisions. Leave production telemetry, scheduler changes, tuning defaults, public API changes, external interoperability, media and automated performance gates outside this change.

## Decisions

### Run isolated local roles

Build the Go integration test harness under `integration/performance` with an explicit load entry point. Select the peer and target executables independently. Run a controller and two fresh child processes per trial. Use inherited pipes for readiness, bounded summaries and stop signals. Each child owns its endpoints and workload state. A single-process benchmark would combine the peer's CPU samples and live heap with those of the target.

Use public SipForge APIs for measured operations. For server tests the peer schedules arrivals. For client tests the measured process schedules client operations and the peer responds. Measure idle driver overhead separately and identify harness frames in profiles. Use a scripted registrar fixture for challenges and grants. Pin the controller and peer binaries and configuration across target comparisons. Record hashes for both, the target binary and the workload driver source. Rebuild only the target against each library revision using identical harness sources and build settings. If the driver or peer changes, label the result as a comparison of the whole pair and withhold target-specific attribution.

Allow only harness-owned loopback listeners and destinations, synthetic data and local trust roots. Bind ephemeral ports and prevent external resolution or redirects. Reject invalid or excessive plans before launch. Bound workers, connections, queues, in-flight work, payloads, result storage, profile sizes and wall time. On cancellation, stop arrivals, release owned handles, close endpoints and sockets, then reap both children. Enforce a separate parent timeout and terminate stuck children. Ordinary tests run short deterministic checks only.

### Stage workloads instead of running a full Cartesian product

| Series | Primary observations |
| --- | --- |
| Existing component benchmarks | Run affected benchmarks with `-benchmem -count 5`. Separate warmed scratch, convenience parsing, writing, cloning, timer operations and transaction indexing. |
| Stateless and stateful OPTIONS | Compare UDP and persistent TCP first. Repeat on TLS, WS and WSS. Separate connection establishment from reuse. Validate matching final responses. |
| Call processing | Exercise UDP and TCP INVITE, 200, ACK, configurable hold, BYE and 200. Vary SDP size. Report setup rate, complete calls/s and active dialogs independently. |
| User agent | Compare idle and active clients, plain and challenged REGISTER, refresh and deregistration. Include persistent WSS and measure client-side costs. |
| Stress and recovery | Drop a selected UDP final at the peer, stall a stream reader with a deadline, burst large then small messages and sustain long-lived calls. Verify replay, bounded refusal, progress and eventual release. |

Start with a low-rate control. Suggested defaults for investigation are 15 s warm-up, 60–180 s steady steps and a separate 30–60 minute soak. Increase the rate geometrically within a declared ceiling. Extend warm-up through the relevant retention window before measuring steady occupancy. Separate independent steps with full recovery or fresh processes. Hold offered load and aggregate resource budgets fixed when varying one versus multiple endpoints. Sweep target GOMAXPROCS through distinct available values from 1, 2, 4, 8 and the host limit. Vary concurrent populations separately.

### Account for limits and missed arrivals

Run unmodified defaults and a separately recorded finite capacity plan. The [default endpoint](../../../../endpoint/config.go#L74) allows 128 pending timers and 1,024 transactions. At 100 successful stateful UDP OPTIONS/s, [32 seconds of server retention](../../../../transaction/timers.go#L20) imply about 3,200 completed transactions at equilibrium if all are admitted. Size the second plan for timer, transaction, byte, replay and I/O demand with explicit headroom and a host budget. Preserve Timer J and K. Count observed local capacity errors even if a response already reached the peer. Keep unexplained losses unclassified.

Pace independent flow starts against monotonic deadlines with a bounded in-flight set. A completion-driven loop hides stalls. Miss overdue slots beyond a declared tolerance instead of catching up in a burst. Record intended start, actual attempt and terminal time on the same clock. Use bounded histograms with declared precision and overflow counts. Report scheduling lag, attempt-to-result and scheduled-to-result latency by outcome, including sample sizes. Separate completions within each window from eventual outcomes of its arrival cohort.

- Scheduled = missed + attempted.
- Attempted = rejected locally + completed successfully + failed + timed out + cancelled + unresolved.
- Count wire repeats, duplicates and peer observations separately. Fail accounting on a second logical completion.

For each ordinary sweep declare a maximum unsuccessful fraction, a p99 limit for scheduled start to successful terminal result, a minimum positive success sample count, a maximum increase in outstanding flows across the steady window and a drain deadline. Compute the unsuccessful fraction as (scheduled minus successful) divided by scheduled for the steady arrival cohort after drain. Include rejections, errors, timeouts, cancellations, unresolved attempts and misses. Empty cohorts and insufficient samples cannot pass. Exclude intentional fault and overload runs from capacity claims.

Use at least three independent unprofiled repetitions per candidate step. A sustainable step meets all declared criteria on every repetition, with no generator misses, accounting errors or residual work. Report the first failing step and last consecutive passing step. Flag generator or host constraints as inconclusive for endpoint capacity. Keep results descriptive when criteria are absent. Avoid extrapolating beyond tested rates.

### Separate measurement from diagnostics

Collect per-role process CPU time per successful operation, allocations and bytes per attempt, throughput, GC CPU and pauses, goroutine counts, heap and available RSS. Keep denominators explicit and mark unavailable values. Use standard Go runtime metrics and local OS accounting where supported. Compare multiple known live populations against an idle control for transactions, dialogs, sessions, connections, registrations, pending timers and held frames. Report incremental bytes per observed unit. Label composite costs when resources cannot be isolated. Compare frame holds against copying under identical traffic. Report public counters and harness-owned counts separately from inferred values.

Repeat a fixed workload in diagnostic processes using Go CPU and memory profiles, goroutine snapshots, sampled mutex and block profiles and a short trace. Record sampling settings. Capture heap at idle, under load, after the burst, during drain and after expiry with the endpoint still open. Use consistent GC boundaries in diagnostic runs. Compare live bytes and allocation deltas separately. Check final cleanup again after close. Retained capacity alone cannot establish a leak.

Keep binaries, traces and profiles in a private run directory outside Git. Verify readability with Go tools and document local flame graph inspection. Emit versioned JSON and a Markdown comparison with commit, dirty state, toolchain, build flags, OS, CPU, budgets, corpus, seed, pacing, role, phase durations, observations and spread. Compare matched repetitions only. Allow intentional sweep axes and identify other differences. Use benchstat for repeated Go benchmark comparisons when available. Rank observed hotspots by measured contribution and confidence, including evidence against alternate causes.

## Risks / Trade-offs

- Shared host contention can limit both roles. Record peer CPU and lag, repeat with headroom and disclose unresolved limits.
- Profiles perturb timings and may reveal local paths. Restrict access, bound captures and publish only reviewed aggregate evidence.
- A full sweep can be expensive. Stage inexpensive correctness checks before long runs and record missing evidence explicitly. Keep load and soak execution opt-in.
