## Context

Roadmap change 85 follows transaction ownership and the dialog identity
extraction. The source requirements are from
`handoff/openspec/specs/sip-dialogs/spec.md`, including identity, fork
creation, route and sequence handling, usage dispatch and Replaces.
Event and INVITE usages exercise the same branch registry.

## Decisions

1. Use a typed domain registry and live branch state under the endpoint's
   existing lock. Check admission, key and size before modifying either
   branch or index. Endpoints retain their resource reference accounting.
2. Keep dialog usage ordering and selection with the live registry of
   usages. Endpoint adapters supply application callback arguments and
   preserve the existing receive and transaction serialization boundaries.
3. Replaces selects live or still-referenced retired branches with existing
   wire checks and eligibility. Transfer the resulting owned dialog only
   after the endpoint validates and acquires its reference under the lock.
4. Keep notifier creation and incoming transaction association in the
   same endpoint admission critical section. Retain the existing deferred
   diagnostic boundary.

## Verification

Run the domain tests and endpoint dialog and transaction tests. Exercise
forks, sequence ordering, usages, UPDATE, ACK, Replaces and ignored or failed
admission, then run all packages normally and under the race detector.
