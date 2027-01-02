# Local SIP performance investigation

The opt-in integration harness measures public SipForge signaling APIs in a local
driver and responder. A controller supervises a measured process and one or more independent
peer processes.
See the [measurement design](../openspec/changes/archive/2027-01-02-add-performance-load-harness/design.md)
and [initial evidence](../openspec/changes/archive/2027-01-02-add-performance-load-harness/evidence.md).

## Build and smoke test

Use the repository root and a private directory outside the checkout.

```sh
run_dir=$(mktemp -d)
GOWORK=off GOTOOLCHAIN=local go test -c -buildvcs=true \
  -o "$run_dir/perf" ./integration/performance
"$run_dir/perf" -test.run '^TestPerformance$' -test.v \
  -test.timeout=30s -perf-run
```

The smoke test offers five stateless UDP OPTIONS exchanges per second for two
seconds, with two seconds for recovery. The controller prints the unique
artifact directory containing `result.json` and `report.md`. Ordinary
`go test ./...` runs only bounded correctness tests. The process runner uses inherited file descriptors and supports macOS and Linux. The long workloads
require the explicit `-perf-run` flag.

## Plan

Save a JSON plan outside the checkout and pass its path with `-perf-plan`.
Fields omitted from the plan use smoke-test defaults. Durations use integer
nanoseconds. The following example measures a UDP stateful server at 100/s
with the increased finite capacity configuration.

```json
{
  "Role": "server",
  "Transport": "udp",
  "Scenario": "stateful",
  "Mode": "steady",
  "Rate": 100,
  "InFlight": 256,
  "CPU": 4,
  "Endpoints": 1,
  "Warmup": 35000000000,
  "Duration": 60000000000,
  "Drain": 35000000000,
  "HighCapacity": true,
  "Profile": false,
  "MaxOutput": 67108864
}
```

```sh
"$run_dir/perf" -test.run '^TestPerformance$' -test.v \
  -test.timeout=5m -perf-run -perf-plan "$run_dir/plan.json"
```

| Plan field | Values and meaning |
| --- | --- |
| Role | `server` or `client` selects measured process and diagnostic target. |
| Transport | `udp`, `tcp`, `tls`, `ws`, `wss`. Secure connections use local generated trust material. |
| Scenario | `stateless`, `stateful`, `call`, `register`, `register-auth`, `burst`, `slow-reader`. |
| Mode | `steady`, `step`, `burst`, `soak`. Repeat independent invocations at each rate for a stepped sweep. |
| Rate, InFlight | Planned arrivals per second and maximum simultaneous driver flows. |
| CPU, Endpoints | Effective target Go parallelism and 1, 2 or 4 endpoints in the target role. |
| Generators, GeneratorCPU | Omit both for the original single-driver path. Explicitly select 1, 2, 4 or 8 independent TCP server OPTIONS generators, with Go parallelism per generator (default 2 or available host CPU count). |
| BatchInterval | Explicit parallel plans can group slots at planned 1–10 ms intervals (nanoseconds); zero uses uniform slots. |
| Warmup, Duration, Drain | Phase lengths in nanoseconds. |
| Payload, Hold | Payload size in bytes and call holding time in nanoseconds. |
| Tolerance | Maximum scheduling lateness in nanoseconds. Zero selects 2 ms. |
| HighCapacity | Select an aggregate 32-fold increase in count and byte limits with unchanged timer-worker budget. The default profile and its limiting behavior are also measured. |
| DropFinal | Drop the first final in each stateful UDP OPTIONS exchange. |
| Profile | Enable profiles for the selected role. |
| Output | Existing output base directory outside the checkout. |
| PeerBinary, TargetBinary | Independently selected executable paths. Default is the controller executable. |
| MaxOutput | Output size budget in bytes. |

The server retains completed UDP non-INVITE transactions for 32 seconds by
default. Allow at least that much warm-up and drain for steady-state retention
observations. Timer K on the UDP client has a five-second default. Successful INVITE transactions on reliable transports also have a 32-second default retention window. The report checks quiet time from the latest observed SIP activity at cutoff. Include enough drain for late BYE and registration finals. Keep protocol timing identical across configurations.

## Workload matrix

Run each ordinary capacity step three times with identical plans and fresh
processes. Start at a low rate and increase within host and plan limits.
Use stable loss, latency and backlog criteria chosen before the sweep.

| Series | Transport | Roles | Parameters |
| --- | --- | --- | --- |
| Stateless OPTIONS | All five | Both | Empty and larger payloads, default and increased capacity |
| Stateful OPTIONS | All five | Both | Default timers, default and increased capacity |
| Calls | UDP, TCP | Both | Configurable SDP and holding time |
| Registration | UDP, WSS | Client | Plain and Digest challenge, renewal, deregistration |
| Scaling | UDP, TCP | Both | CPU 1, 2, 4, 8 and available maximum, endpoint count and concurrent population |
| Loss | UDP | Both | Stateful, DropFinal enabled |
| Slow consumer | Stream | Server | Bounded blocked reads and unrelated flow |
| Burst | UDP, TCP | Server | Large then small payloads, recovery |
| Soak | UDP, TCP | Both | Sustained rate with unchanged protocol timers |

For reliable transports the steady phase reuses established connections. The report includes aggregate setup time, count and summed connection acquisition time. The slow-reader fixture uses TCP.
A long-hold call remains active until BYE, so establishment and completed
call rates describe different observations. Registration operations include
a refresh before deregistration.

## Profiling

Repeat a representative plan with `Profile` enabled. Keep those runs out of
unprofiled capacity statistics. Use the actual profile filenames printed in
the per-run report.

```sh
go tool pprof -top "$run_dir/perf" /path/to/cpu.pprof
go tool pprof -top -sample_index=alloc_space "$run_dir/perf" /path/to/allocs.pprof
go tool pprof -top -sample_index=inuse_space "$run_dir/perf" /path/to/heap.pprof
go tool pprof -http=127.0.0.1:0 "$run_dir/perf" /path/to/cpu.pprof
go tool trace /path/to/trace.out
```

Inspect the flame graph through the local pprof interface. Compare CPU flat
and cumulative cost, allocated bytes and live heap. Keep raw profiles and
binaries outside version control.

Resource population probes are independently opt-in.

```sh
"$run_dir/perf" -test.run '^TestPerformancePopulations$' -test.v \
  -test.timeout=45s -perf-populations "$run_dir"
```

## Comparing results

Pin the peer and controller executables when rebuilding the target with
identical harness sources. The report carries executable hashes, driver
identity and build information. Compare the same transport, role, payloads,
connection policy, capacity, timers, pacing and phase lengths.

Latency values are nanoseconds. Quantiles use nearest-rank upper bounds of
bounded logarithmic buckets, with at most 1/16 relative bucket width for
ordinary durations and explicit overflow above 24 hours. Successful cohort
latency is measured from the planned arrival to the result on the driver's
monotonic clock. Exchange latency begins at the actual attempt. The result
also records completions in each phase and eventual cohort outcomes.

At rates of at least 500/s, the driver uses a timer and a short scheduler-yield loop near the deadline. The measured client CPU includes this pacing overhead. The controller records an active-phase sample in addition to the phase boundary samples.

A saturated generator invalidates a claim about endpoint capacity. Count
every scheduled operation in the unsuccessful fraction, including local
refusals, misses and timeouts. Distinguish source-level capacity errors from
unclassified loss. Treat the highest passing step as a lower bound when no
failing step was observed. Consider live heap after expiry, retained protocol
state and final close before concluding an allocation is leaked.


Use a colon-separated list of private result files on macOS and Linux.
Set the acceptance criteria before collecting the samples.

```sh
"$run_dir/perf" -test.run '^TestPerformanceSweep$' -test.v \
  -perf-sweep-results "$trial_paths" -perf-sweep-max-unsuccessful 0.01 \
  -perf-sweep-max-p99 50ms -perf-sweep-min-success 10 \
  -perf-sweep-max-backlog-growth 10
"$run_dir/perf" -test.run '^TestPerformanceCompare$' -test.v \
  -perf-compare-base "$baseline_paths" -perf-compare-candidate "$candidate_paths"
```

The sweep checks independent repetition identities, distinguishes target and
peer capacity errors, and reports a lower bound or first failing rate.
Cross-revision comparisons require equivalent explicit endpoint limits and
observed transaction timer settings. With default-valued limits, the public API
provides no effective limit snapshot, so the report withholds target-only
attribution when the build changes.


## Preserving baseline evidence

The accepted initial baseline has been copied to a private, persistent
directory outside the checkout:

```text
~/.local/share/sipforge/performance-baselines/2027-01-02-03e75b136a9e/
```

It contains the pinned `perf-final` executable, 105 original trial result
and report pairs, captured profiles, verification logs and the relative
paths in `trial-manifest.json`. Use the manifest to select repeatable
comparison inputs. The executable SHA-256 and result files were verified
against the original run.

The [roadmap](roadmap.md#approved-performance-follow-up) records the approved
production optimization and multiple-generator changes. The initial TCP
capacity measurements used one generator process. Preserve those results
when comparing the extended harness.

The archived evidence for [UDP admission](../openspec/changes/archive/2027-01-02-optimize-udp-send-admission/evidence.md),
[SIP message preparation](../openspec/changes/archive/2027-01-02-optimize-sip-message-allocations/evidence.md) and
[parallel TCP generators](../openspec/changes/archive/2027-01-02-add-parallel-load-generators/evidence.md) records the matched component and endpoint results.

## Parallel TCP generators

Set `Generators` explicitly even for the one-generator control in a new
parallel sweep. This selects the shared-start pacing path for a TCP server
with stateless or stateful OPTIONS and steady, step or soak arrivals. It uses
one independent peer process and one persistent connection per generator.
The following plan offers 20,000 exchanges per second across four connections
to one measured endpoint with four target CPU slots. The 4,096 aggregate
in-flight slots are divided equally between the four generators.

```json
{
  "Role": "server",
  "Transport": "tcp",
  "Scenario": "stateless",
  "Mode": "steady",
  "Generators": 4,
  "GeneratorCPU": 2,
  "Rate": 20000,
  "InFlight": 4096,
  "CPU": 4,
  "Endpoints": 1,
  "Duration": 4000000000,
  "Drain": 2000000000,
  "Tolerance": 10000000,
  "HighCapacity": true,
  "Profile": false,
  "MaxOutput": 67108864
}
```

Use the existing build and `-perf-plan` commands. Set `Endpoints` to 2 or 4
while keeping `Generators`, target CPU and increased capacity identical to
compare endpoint populations. Each endpoint receives the corresponding
number of independently acquired connections. `Endpoints` must divide
`Generators`. The plan supports aggregate rates through 100,000/s and the
existing 4,096 in-flight and total arrival bounds. Explicit parallel runs
require controller and worker executables with the same embedded driver
identity. For repeated runs, hold all binary and topology inputs fixed.

The controller assigns each planned arrival to one generator by interleaving
slots of the global schedule. The processes use the same local-host start
instant and independent monotonic clocks. IDs remain unique over the entire
warm-up and steady sequence. High-rate explicit generators poll the deadline
in bounded batches with periodic scheduler yields. Every skipped slot is
counted. A nonzero `BatchInterval` is an explicit alternate arrival cadence
with fixed planned batches, useful when uniform slots remain generator
limited. Generators are staggered within each batch interval, including the
last partial interval, and use a bounded clock poll near the deadline. The
count and unique IDs remain the same. A batch that is past its own next
boundary is never released later. Compare batch and uniform capacity as distinct workload
configurations. Generator phase observations are retained individually and the
server cutoff is captured before any generator closes its connection.

The version 2 result contains the complete per-generator reports and aggregated cohort
counts with percentiles recomputed from bounded histogram buckets. Individual
resource observations include effective CPU slots, CPU fraction over the
steady metric interval, allocation costs, connection setup and recovery.
Independent peak outstanding counts give an upper bound on the simultaneous
total. A missing or malformed worker, any missed arrival, peer capacity
refusal or generator CPU fraction greater than 90% makes target capacity
attribution inconclusive. The latter threshold describes observed process CPU
relative to effective GOMAXPROCS. Host contention can still affect all workers.
Profile the measured server in a separate diagnostic run.

Use the existing sweep report for each fixed topology with at least three
fresh unprofiled repetitions per step. Compare the resulting highest passing
and first failing rates across topologies. Results from the archived
one-generator driver (version 1) remain readable, but the changed driver identity
prevents attribution of an across-driver speedup to the production target.

The supplemental independent raw TCP peer probe, including its source, exact
latency vectors, binary identities and reproduction parameters, is documented
in [performance optimization evidence](../openspec/changes/archive/2027-01-02-add-parallel-load-generators/evidence.md#independent-raw-tcp-peer-diagnostic).
It uses a separate local target workload and traffic source. Keep its capacity
observations separate from the public-peer harness reports.
