# Tasks

## 1. Session ownership and wire support

- [x] 1.1 Add session registry, state snapshots, branch binding, callback order and final reference release.
- [x] 1.2 Add session-owned frozen INVITE success and ACK replay, same-flow transport ownership and one-shot endpoint scheduler support.
- [x] 1.3 Add the owned initial response header pattern and tests for response identity, replay admission and transaction timer independence.

## 2. Initial client session

- [x] 2.1 Verify Null preparation, Calling submission, transaction-only Trying, Early progress, failure and local timeout.
- [x] 2.2 Verify direct and delegated ACK, repeated successes, and early versus committed offer and answer.
- [x] 2.3 Verify the late offer callback, supplied answer and rejected offer ACK then BYE.

## 3. Initial server session and verification

- [x] 3.1 Verify unsent 420, 415 and 488 outcomes and preserved ownership.
- [x] 3.2 Verify prepared response sequence, tagged progress, direct success, failure and offered or offerless SDP.
- [x] 3.3 Verify matching ACK, frozen reliable repeats up to the original deadline, late ACK suppression and local timeout BYE.

## 4. Integration and completion

- [x] 4.1 Run format, test, race, vet, build, OpenSpec and local platform checks.
- [x] 4.2 Complete independent code and protocol reviews and resolve findings.
- [x] 4.3 Record evidence and verify readiness for synchronization and archive.
