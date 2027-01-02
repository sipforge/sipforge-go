# Proposal

## Why

SipForge has component benchmarks and a [dispatch experiment](../../../../integration/dispatch/workload_test.go#L545), but neither establishes how a real endpoint scales through complete SIP exchanges. We need repeatable measurements to distinguish CPU cost, memory retention, contention, resource limits and generator saturation before selecting optimizations.

## What Changes

- Add an opt-in local harness that drives public SipForge APIs in separate processes and measures both server and client roles.
- Exercise stateless and stateful OPTIONS, calls with SDP, sustained dialogs, authenticated registration and refresh. Cover UDP, TCP, TLS, WS and WSS, including loss, slow readers, bursts and recovery where applicable.
- Vary offered rate, concurrency, CPU parallelism, endpoint count and bounded capacity. Measure successful completions, latency distributions, refusals, retransmissions and resource use through expiry and shutdown.
- Automate local CPU, allocation, live heap, goroutine, mutex and block profiles plus short runtime traces in separate diagnostic runs.
- Produce comparable machine-readable results, a readable report and an initial baseline with ranked findings. Use separate changes for measured optimizations and any future regression thresholds.

## Capabilities

### New Capabilities

- `sip-load-measurement` defines how maintainers run bounded local workloads, account for outcomes, collect profiles and compare results across revisions.

### Modified Capabilities

None.

## Impact

The harness belongs alongside integration tests, with a runbook and sanitized evidence linked from the [roadmap](../../../../docs/roadmap.md#performance-and-memory-checks) and [coverage matrix](../../../../docs/coverage.md#go-only-cross-cutting-requirements). This is a Go-only measurement capability. Existing SIP requirements, endpoint defaults, public APIs, module dependencies and default CI workload stay unchanged.

Use synthetic local peers and existing transports including the WS/WSS implementation from change 104. Keep binaries and raw profiles outside the checkout. Scope excludes an application registrar, proxy, B2BUA, media handling, remote targets and production instrumentation.
