# Proposal

## Why

The accepted [initial baseline](../2027-01-02-add-performance-load-harness/evidence.md)
completed all offered TCP exchanges at 10,000/s, but a single generator
missed arrivals at 20,000/s. Transport saturation therefore remains unknown.
Parallel local generators can divide scheduling and traffic production while
holding the measured server process and its aggregate endpoint limits fixed.

## What Changes

- Add an explicit parallel generator plan for TCP server OPTIONS workloads.
  Retain the existing single-driver path as the archived control.
- Assign independent paced shards and persistent connections to one or more
  server endpoints under the same aggregate target resource budget. Provide
  explicitly timed microbatches when uniform arrival pacing remains limited
  by generator scheduling jitter.
- Report individual generator arrival accounting, CPU, samples, limits and
  recovery. Merge complete cohorts and bounded latency distributions and
  identify insufficient generator headroom or missing workers.
- Repeat TCP capacity sweeps across one, two, four and further bounded
  generators as needed, and compare target endpoint populations.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-load-measurement`: Parallel locally paced generator processes and
  complete aggregate evidence for TCP capacity assessment.

## Impact

Opt-in integration/performance harness, result schema, runbook, evidence and
acceptance tests. No production SIP API, protocol behavior or dependencies.
