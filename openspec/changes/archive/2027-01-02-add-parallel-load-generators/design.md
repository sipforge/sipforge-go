# Design

## Context

The accepted measurement [spec](../../../specs/sip-load-measurement/spec.md)
and [baseline](../2027-01-02-add-performance-load-harness/evidence.md) already cover the
public endpoint API and isolated local processes. This extension addresses
parallel TCP capacity measurement. The current pacing driver skips overdue
slots rather than releasing a catch-up burst, and the original comparison
rejects generator misses. Preserve those evidence rules. This change adds
only Go-specific measurement behavior; the handoff SIP transport, message
and transaction requirements remain the workload contracts.

## Goals / Non-Goals

Measure stateless and stateful TCP OPTIONS server workloads with independent
processes and one persistent connection per generator. Vary generator count
and endpoint population, with fixed aggregate target CPU and limits. Retain
per-generator metrics and produce a reconciled aggregate from actual
observations. The existing opt-in single-generator role/transport/workload
matrix remains available. No production library change or external targets.

## Decisions

An explicit `Generators` plan field accepts 1, 2, 4 or 8. Omission selects the
existing one-generator controller and pacing control. Explicit parallel plans
select TCP server OPTIONS in steady, step or soak mode; each generator has a
configurable `GeneratorCPU` (default two or available CPU count, whichever is
lower). `Endpoints` divides `Generators`, and the aggregate `InFlight` bound
is split by integer quotient and remainder. The target's limits and CPU
remain based on the original plan. Each generator establishes one connection
to the announced endpoint selected by its index modulo target endpoint count.
Profiles, when requested, remain confined to the measured server process.
Explicit `BatchInterval` optionally groups the original scheduled slots at
fixed 1–10 ms phase-relative intervals. Each generator is staggered within its
interval by its index divided by generator count, including a final partial
interval. A bounded clock poll near each deadline reduces timer wake jitter. Zero retains uniform pacing. The
initial uniform pilot still observed late slots on all tested 20,000/s and
40,000/s topologies. Fixed planned batches allow a separate capacity
measurement with lower timing and scheduling overhead. The offered count and
unique slot identity remain unchanged. A batch that is already past its own next
boundary is missed; only the current planned batch may be submitted. Each
actual attempt remains subject to its scheduled time and tolerance. Report
this cadence explicitly and compare only matched cadence.

All peers and the target must report the controller's embedded driver identity
for an explicit parallel trial. The controller starts every generator after
readiness, with one future local-host wall-clock timestamp converted once to
its process-local monotonic origin. Each warm-up and steady phase enumerates
its original global slots; generator index `i` out of `n` owns indices
`i + k*n`. Arrival times are computed with the original aggregate rate and
IDs include the global warm-up offset, avoiding duplicate logical identities
and rounding drift. Missed slots remain misses. Bound each worker's live work
by the assigned share. For no warm-up, sample the loaded boundary just before
the shared start. Local time and CPU observations remain process-specific.

The controller keeps each generator's event stream ordered and advances the
server phase only when every generator reports that phase. At cutoff the
server captures pre-close state and acknowledges all generators before they
may close. Early failure preserves available worker results, identifies missing
ones and cancels and joins all processes. A single worker report is wire-size
bounded to 1 MiB; the controller JSON result is bounded to 16 MiB, the
Markdown report to 1 MiB, and profiles to half the output budget. Explicit
plans reserve at least 34 MiB for the combined artifacts and at most eight
individual reports. No peer can send arbitrary destinations or output paths.

Serialize sparse nonzero histogram bucket counts with each raw generator's
latency summary, including overflow and sample totals. Merge seen counts and
outcomes by summation, and recompute nearest-rank quantiles from merged
buckets. Do not average per-generator percentiles or sum independent peaks as
if observed simultaneously. Each worker's planned slots, reconciled cohort,
latency sample counts, build identity, settings and phase evidence must match
its assignment. Missing or invalid worker evidence makes the trial incomplete.
Keep the individual process metrics and CPU, including the steady interval CPU
fraction relative to effective generator GOMAXPROCS. For explicit parallel
runs, CPU evidence absent or above 90% in any generator means insufficient
headroom for target attribution. Any missed arrival, peer limit refusal,
accounting discrepancy or missing generator is also inconclusive. Keep original
capacity thresholds and classify only complete eligible repetitions. The
controller writes version 2 JSON with the extended evidence. Reading version 1
baseline reports remains supported when no explicit generator fields are present. Comparison keys include generator count,
CPU and target endpoint topology, plus existing build and driver identities.

## Verification

Test exact fractional-slot partitioning, disjoint global identity, aggregate
in-flight bounds, shared start, phase barrier/cutoff and abort cleanup;
merge known distributions with unequal counts and overflow; reject malformed
or missing generator data; test topology and build incompatibility. Run real
short local TCP trials with one and multiple generators and target endpoints.
Run repeated unprofiled capacity steps with independently selected plans and
fixed target resources, using 1% unsuccessful, 50 ms successful p99, at least
ten successful samples and at most ten additional outstanding flows across the
steady window, with no misses or insufficient generator headroom. Report
passing bounds, failing target steps when observed, and any host limitations.

## Risks / Trade-offs

A shared machine still has finite CPU and network resources. Generator CPU
fractions and misses quantify their observed headroom, but do not by themselves
prove absence of host contention. Report an inconclusive step when generator
or host constraints interfere. A phase boundary joins local observations from
slightly different scheduling instants; retain each process's actual sample
interval. Diagnostic profiles may perturb pacing and are excluded from
capacity sweeps.
