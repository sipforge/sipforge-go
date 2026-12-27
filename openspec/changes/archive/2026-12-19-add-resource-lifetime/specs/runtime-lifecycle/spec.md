## Purpose

Define per-owner cleanup and protected lifetime for local resources shared by SipForge services.

## ADDED Requirements

### Requirement: Owner-local construction and cleanup

Service resources SHALL belong to a single owner and SHALL unwind partial construction in reverse registration order. Final cleanup SHALL complete synchronously and run every retained registration once, including repeated registration of a callback. Recreating an owner SHALL begin with an empty set of cleanup registrations.

#### Scenario: Reverse cleanup and fresh owner state (handoff runtime-lifecycle 1–6)

- **WHEN** a resource owner closes after successful or partially successful setup
- **THEN** it SHALL run registered actions once, in reverse order, before returning
- **AND** repeated close SHALL preserve the result without repeating callbacks
- **AND** an independent owner SHALL retain its own resources and registrations

### Requirement: Stable failures after teardown

Construction and cleanup failures SHALL remain inspectable through returned Go errors after teardown. When both fail, the returned error SHALL expose both causes.

#### Scenario: Clean up a failed construction (handoff runtime-lifecycle 7–8)

- **WHEN** construction fails after acquiring some resources and a cleanup action also reports an error
- **THEN** all registered cleanup SHALL complete and the error SHALL identify the construction failure and cleanup failure independently

### Requirement: Shared resource ownership and retirement

A new shared resource SHALL begin with zero retained references. Retain SHALL create one owned reference while the resource is live. Releasing the last reference SHALL retire the resource and invoke all still-registered handlers once before returning a finalization result.

#### Scenario: Retain, remove a handler and finalize (handoff runtime-lifecycle 11–13)

- **WHEN** callers retain two references, remove one handler registration and release each reference
- **THEN** the first release SHALL report ordinary completion and leave the resource live
- **AND** the last release SHALL report finalization after running the retained cleanup handlers
- **AND** new retains SHALL fail once retired

#### Scenario: Race the final two references (handoff runtime-lifecycle 14)

- **WHEN** two goroutines release the last two independent references concurrently
- **THEN** exactly one SHALL report finalization and each remaining handler SHALL run once

### Requirement: Synchronized resource access

An acquisition for synchronized use SHALL pin the resource until the guard is released. Guarded use SHALL exclude other guarded operations on the same resource.

#### Scenario: Finalize after the last guard (handoff runtime-lifecycle 15)

- **WHEN** a caller acquires a guard and then releases the only other reference
- **THEN** the resource SHALL remain live during guarded use
- **AND** releasing the guard SHALL report synchronous finalization if it holds the last reference

### Requirement: Optional reference diagnostics

When tracking is enabled, each owned acquisition SHALL have an independent ownership state. Releasing the same acquisition twice, including concurrently, or releasing it after transfer SHALL panic before decrementing the resource again. Bounded snapshots SHALL report ownership metadata and omitted counts independently of tracking correctness.

#### Scenario: Saturated reporting with a live sibling (ADR 0001)

- **WHEN** the registry is full and a caller releases or transfers an acquisition while another reference remains live
- **THEN** repeated release of the original acquisition SHALL panic
- **AND** the sibling SHALL remain valid and final cleanup SHALL still run once after the last legitimate release
- **AND** the snapshot SHALL indicate omitted records without retaining application data
