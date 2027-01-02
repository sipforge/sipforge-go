# sip-load-measurement Specification

## Purpose

Let maintainers measure local SIP workloads reproducibly and identify the causes of throughput, latency and memory limits.

## Requirements

### Requirement: Bounded local runs

The harness SHALL require explicit load execution, use synthetic loopback traffic, preserve certificate verification and bound duration, concurrency, queued work and output. It SHALL isolate the measured process from its peer and clean up both on success, failure or cancellation.

#### Scenario: Reject an unsafe run

- **WHEN** a plan selects an external destination or exceeds a configured bound
- **THEN** the harness SHALL reject it before sending traffic

#### Scenario: Interrupt a blocked run

- **WHEN** a peer stops reading and the run reaches its deadline
- **THEN** the harness SHALL stop new submissions, reap children within the shutdown bound and report incomplete work

### Requirement: SIP workload outcomes

The harness SHALL distinguish stateless and stateful OPTIONS, calls with configurable SDP and holding time, authenticated REGISTER and refresh. It SHALL measure client and server roles, cover UDP, TCP, TLS, WS and WSS and count logical completions separately from transmissions.

#### Scenario: Replay a lost final response

- **WHEN** a UDP peer discards the first stateful OPTIONS final and receives the replay after a retry
- **THEN** the run SHALL report one successful exchange and account for the additional transmissions separately

#### Scenario: Complete a call

- **WHEN** an INVITE succeeds and the dialog remains active after ACK
- **THEN** the report SHALL distinguish establishment and active occupancy from a complete call ending with a successful BYE exchange

#### Scenario: Renew a challenged binding

- **WHEN** an initial REGISTER succeeds after a challenge and a scheduled renewal succeeds
- **THEN** the report SHALL count one successful registration, one challenge retry and one refresh

### Requirement: Independent load and complete accounting

The harness SHALL schedule new flows independently of previous completions during steady, stepped, burst and soak runs. It SHALL reconcile planned arrivals, generator misses, submissions and mutually exclusive outcomes. Reports SHALL distinguish scheduling delay from exchange latency and show sample counts, p50, p95 and p99 with errors and timeouts.

#### Scenario: Fall behind the requested rate

- **WHEN** 100 arrivals are due, the driver misses 10 and 5 of the remaining 90 time out with all others successful
- **THEN** the report SHALL show 10 misses, 90 attempts, 5 timeouts and 85 successes
- **AND** the run SHALL be ineligible to establish the target's sustainable rate

### Requirement: Scaling and saturation evidence

The harness SHALL record effective CPU parallelism, endpoint count, limits and timer settings. It SHALL compare default and explicitly increased finite capacities under identical protocol timing. It SHALL report the highest repeatably sustainable tested load under declared criteria and the first failing step when observed, identifying insufficient evidence.

#### Scenario: Reach a configured limit

- **WHEN** an endpoint reports capacity exhaustion while the generator keeps pace
- **THEN** the report SHALL identify the observed refusal separately from CPU saturation and preserve the configuration

#### Scenario: Reject fast failures as evidence of capacity

- **GIVEN** a limit of 1% unsuccessful scheduled operations
- **WHEN** 90 of 100 scheduled operations are rejected immediately and 10 succeed with low latency
- **THEN** the step SHALL fail with 90% unsuccessful operations even if no packet is lost
- **AND** a step with zero successful results SHALL never pass

#### Scenario: Stop before saturation

- **WHEN** all tested steps meet the declared criteria
- **THEN** the report SHALL label the highest passing step as a lower bound

### Requirement: Resource use and recovery

The harness SHALL report CPU cost, allocation volume, live heap, goroutines, GC activity and available resident memory separately. It SHALL estimate incremental memory per resource from measured populations and distinguish protocol retention from outstanding work after drain.

#### Scenario: Drain after a burst

- **WHEN** large messages give way to small requests and arrivals stop
- **THEN** the report SHALL compare idle, loaded, draining and recovered samples with their outstanding counts
- **AND** a deadline reached before expected retirement SHALL yield an incomplete recovery result

### Requirement: Isolated diagnostic capture

The harness SHALL automate CPU, heap, allocation, goroutine, mutex and block profiles and bounded execution traces for the selected role. It SHALL label diagnostic runs separately from throughput measurements and keep raw artifacts local outside the checkout.

#### Scenario: Capture a matched diagnostic run

- **WHEN** the operator repeats a baseline workload with profiling enabled
- **THEN** the report SHALL associate each capture with its role, phase, settings and workload and identify missing or failed captures
- **AND** diagnostic samples SHALL be excluded from baseline throughput statistics

### Requirement: Reproducible comparison

The harness SHALL produce machine-readable results and a readable summary with revision, environment, workload, repetitions, variability and outcome counts. It SHALL flag incomplete runs and incompatible comparisons and exclude sensitive payloads and credentials from reports.

#### Scenario: Change a workload between revisions

- **WHEN** a comparison finds different payloads or capacity settings in two revision samples
- **THEN** it SHALL name the differences and withhold a revision speedup claim

#### Scenario: Change both participants

- **WHEN** the peer binary or workload driver changes alongside the target revision
- **THEN** the comparison SHALL identify both builds and withhold any speedup claim for the target alone

### Requirement: Parallel generator capacity measurement

The harness SHALL support multiple bounded independent local TCP generator processes for a measured SIP server. It SHALL allocate the offered arrivals and in-flight budget exactly across generators, use persistent connections, retain the target resource budget and coordinate startup, measurement and shutdown. It SHALL preserve each generator's observed counts, CPU, limits and recovery and merge compatible complete latency distributions.

#### Scenario: Divide an offered load across generators

- **GIVEN** a TCP OPTIONS server plan with a fixed aggregate rate, in-flight bound and target resources
- **WHEN** independent generator processes each establish a connection and run their assigned paced slots
- **THEN** every planned arrival SHALL belong to exactly one generator and aggregate counts SHALL reconcile
- **AND** the report SHALL preserve per-generator outcomes, CPU usage, connection setup and effective limits
- **AND** aggregate latency quantiles SHALL come from merged observation distributions
- **AND** an explicit planned batch cadence SHALL preserve the offered count, record actual arrival timing and count missed past batches without releasing a catch-up burst

#### Scenario: Identify insufficient generator evidence

- **WHEN** any generator misses arrivals, exceeds the declared CPU headroom criterion, fails or cannot report a complete result
- **THEN** the harness SHALL identify the affected generator and withhold a target saturation claim
- **AND** available results and missing evidence SHALL remain observable and all processes SHALL be reaped

#### Scenario: Compare persistent connection and endpoint populations

- **WHEN** the maintainer repeats TCP load steps with different numbers of independent generator connections and target endpoints
- **THEN** the report SHALL preserve configured target resource budgets and distinguish the topologies
- **AND** it SHALL label the highest repeatably passing load as a lower bound when no valid failing target step is observed
