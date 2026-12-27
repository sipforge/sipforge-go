# Tasks

## 1. Independent forwarding request preparation

- [x] 1.1 Verify the selected target, owned copied headers and binary body, and unchanged incoming request.
- [x] 1.2 Verify a branch-only Via followed by the original logical Via values, repeatable default branches and distinct explicitly selected legs.
- [x] 1.3 Verify default 70, decrement from one to zero, zero-budget refusal and an application response with 483 before any attempted forwarding.
- [x] 1.4 Verify that normal endpoint transport preparation fills and preserves the staged proxy Via branch.

## 2. Response preparation and upstream eligibility

- [x] 2.1 Verify one logical Via removal even from a grouped value, independent copied response storage and an explicit local result when no Via remains.
- [x] 2.2 Verify accepted upstream delivery using the next Via through its live server transaction. Verify no delivery for missing downstream or upstream correlation, mismatched local Via, downstream 100 and a local-only response.

## 3. Integrated verification

- [x] 3.1 Record formatting, tests, race, vet, build, OpenSpec and local platform results.
- [x] 3.2 Complete independent code and protocol reviews and resolve findings.
- [x] 3.3 Record requirement evidence and verify readiness for local synchronization and archive.

## Workflow follow-up

- Synchronize accepted behavior, archive and validate the resulting OpenSpec state.
