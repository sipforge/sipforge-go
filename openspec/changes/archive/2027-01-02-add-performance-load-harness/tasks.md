# Tasks

## 1. Local execution and ownership

- [x] 1.1 Link the [design](design.md) from the roadmap and Go-only coverage matrix. Verify handoff anchors, unchanged source counts and the WS/WSS mapping to change 104.
- [x] 1.2 Add the opt-in integration runner and bounded run plan. Test invalid rates, overflow, oversized output, external destinations and disabled load by default. Document a local smoke command and run it.
- [x] 1.3 Launch the measured role and fixed peer with readiness and stop coordination. Test partial startup, blocked I/O, cancellation and parent timeout. Verify both processes exit and release their sockets.
- [x] 1.4 Record build identities and environment for controller, driver, peer and target. Document how to pin the peer across revisions and verify a run with independently selected executables.

## 2. Pacing and accounting

- [x] 2.1 Schedule independent arrivals for steady, stepped, burst and soak modes. Test controlled stalls, bounded in-flight work, missed deadlines and absence of catch-up bursts with a controlled clock.
- [x] 2.2 Reconcile arrival cohorts with outcomes through drain. Test 100 scheduled, 10 missed, 5 timed out and 85 successful, plus duplicate callbacks, cancellation and a completion across a phase boundary.
- [x] 2.3 Implement bounded latency distributions and document units, precision and timing origins. Verify p50, p95, p99, overflow and empty samples against known sequences.
- [x] 2.4 Classify sustainable steps using declared thresholds and repeated trials. Test fast rejection of 90 out of 100 arrivals, zero successes, generator saturation, incomplete recovery, inconsistent trials and an all-passing lower bound.

## 3. SIP exchanges and load profiles

- [x] 3.1 Drive stateless and stateful UDP and TCP OPTIONS through public endpoints in both roles. Verify matching finals, one logical outcome, replay after dropping a UDP final and distinct UDP and TCP retirement behavior.
- [x] 3.2 Extend OPTIONS to TLS, WS and WSS. Verify local trust, rejection of an invalid certificate, handshake counts and reuse. Document separate connection setup and steady-state runs.
- [x] 3.3 Add short and sustained UDP and TCP calls with configurable SDP. Verify INVITE, 200, ACK, hold, BYE and 200 ordering, setup counters, live dialog counts and terminal cleanup.
- [x] 3.4 Add a local registration fixture and client runs including persistent WSS. Verify plain registration, challenge retry, automatic refresh, deregistration and release. Confirm credentials stay out of reports.
- [x] 3.5 Add stalled stream readers and bursts of large then small messages. Test bounded rejection, progress on an unrelated flow and recovery. Document the scenario and transport matrix with reproducible commands.
- [x] 3.6 Configure default and increased bounded capacity, CPU sweeps and single versus multiple endpoints. Test aggregate budget conservation, unchanged protocol timers and rejection of plans beyond the host budget.

## 4. Diagnostics and reporting

- [x] 4.1 Sample per-role CPU, heap, allocation, GC, goroutine and available RSS data. Test units, denominators, unavailable observations and separation of protocol retention from incomplete recovery.
- [x] 4.2 Measure idle and multiple known populations of transactions, dialogs, sessions, connections, registrations, timers and held frames. Verify population counts, compare holding against copying and label inseparable costs.
- [x] 4.3 Automate bounded CPU, allocation, heap, goroutine, mutex and block captures plus a short trace outside Git. Verify readability with Go tools and test cancellation, output exhaustion and missing artifacts. Document local profile and flame graph inspection.
- [x] 4.4 Collect comparable diagnostic snapshots at idle, under load, after a burst, during drain and after expiry. Verify an intentionally short drain reports incomplete recovery and confirm cleanup after close.
- [x] 4.5 Emit versioned JSON and Markdown summaries. Test redaction, repeated-run spread, missing data and incompatible builds, workloads and limits. Verify diagnostics never enter baseline statistics and a changed peer prevents target-only attribution.

## 5. Initial evidence

- [x] 5.1 Run the selected component benchmarks with `-benchmem -count 5`. Record toolchain, hardware, corpus, command lines and dispersion. Verify borrowed and owned operations have separate results.
- [x] 5.2 Run the documented workload matrix, including both roles and all five transports. Record unprofiled results with at least three independent repetitions per capacity step. Check totals, peer headroom, scaling and the first limiting condition or lower bound.
- [x] 5.3 Run the bounded soak, loss, burst and slow-reader cases. Report idle, peak and recovered memory, outstanding work and remaining limits. Verify outcomes against the workload contracts in the design.
- [x] 5.4 Repeat representative workloads in diagnostic mode. Publish a sanitized baseline and ranked findings with reproducible evidence, uncertainty and suggested follow-up experiments. Link the report and tests from coverage and verify raw artifacts stayed outside Git.

## 6. Integrated verification

- [x] 6.1 Check changed Go files with `gofmt -l`. With the workspace disabled, run root build, vet, tests with a 3m timeout and race tests with a 5m timeout on Go 1.26 and 1.27, plus the configured lint checks. Verify ordinary tests launch no sustained load.
- [x] 6.2 Run `openspec validate add-performance-load-harness --strict` and `openspec validate --all --strict`. Review the diff, obtain independent code and protocol reviews, resolve findings and record actual evidence and limitations before marking review-ready.
