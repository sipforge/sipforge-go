# Tasks

## 1. Registration configuration and preparation

- [x] 1.1 Test all URI positions, domain addressing, independent From and To, stable Call-ID and locally tagged identity.
- [x] 1.2 Test Contact order and parameters, expiry presence, Contact-free query, replacement tombstones, targeted and wildcard removal, routes and extra fields.
- [x] 1.3 Test snapshot ownership after config changes, destruction and caller input reuse.

## 2. Submission and lifecycle

- [x] 2.1 Verify immutable request ownership and accepted or busy results, stable CSeq across preparation and UDP retransmission, and exact response association.
- [x] 2.2 Verify terminal and final callbacks, independent two-client closure data, deferred/inline local results, 408 distinction and immediate resolver failure before transmission.
- [x] 2.3 Verify reservation, latest-CSeq supersession, busy destruction, forced callback suppression and reserved deregistration after destruction.

## 3. Retries and authentication

- [x] 3.1 Verify synchronous origin and proxy Digest renewal, missing credentials and successive request identity.
- [x] 3.2 Verify deferred renewal, abandonment and one terminal result on consumed-token failure.
- [x] 3.3 Verify successive 423 correction with explicit positive expiry, preservation of removal, equal-minimum refusal and bounded attempts.

## 4. Integrated verification

- [x] 4.1 Run format, test, race, vet, build, OpenSpec and local platform checks with actual results.
- [x] 4.2 Complete independent code and protocol reviews and resolve findings.
- [x] 4.3 Record requirement evidence and verify readiness for local synchronization and archive.

## Workflow follow-up

- Synchronize accepted behavior, archive and validate the resulting OpenSpec state.
