## ADDED Requirements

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
