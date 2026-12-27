# Tasks

## 1. End operations and transaction ownership

- [x] 1.1 Add owned End preparation, submission, cancellation and release, and retain established session ownership independently of INVITE replay.
- [x] 1.2 Verify deferred CANCEL, explicit CANCEL, 487 settlement and successful INVITE racing cancellation.
- [x] 1.3 Verify callee refusal, application BYE admission and timeout, ACK-gated BYE and matching or crossing peer BYE.

## 2. Initial branch handling

- [x] 2.1 Preserve existing fork callbacks and add explicit early ownership with matching response delivery.
- [x] 2.2 Verify distinct early progress and selection of the first unclaimed successful branch.
- [x] 2.3 Verify independent branch ACK/replay, ACK-before-BYE of abandoned successes, and early retirement on the original deadline or failure.

## 3. Integration and completion

- [x] 3.1 Complete formatting, bounded tests, race, vet, build, OpenSpec and applicable local platform verification.
- [x] 3.2 Complete independent code and protocol reviews and resolve findings.
- [x] 3.3 Record requirement evidence and verify readiness for synchronization and archive.
