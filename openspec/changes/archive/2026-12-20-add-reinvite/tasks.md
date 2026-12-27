# Tasks

## 1. Established offer/answer

- [x] 1.1 Integrate bounded modification ownership, prepared messages, current descriptions and root target refresh.
- [x] 1.2 Implement offered and offerless incoming response control, active description default and exact 2xx repeat until ACK or timeout.
- [x] 1.3 Implement offered and offerless outbound re-INVITE, matching ACK and replay, media commit and dialog-loss BYE.

## 2. Collision, cancellation and acceptance

- [x] 2.1 Verify both overlap directions, 500 Retry-After and exact one-retry 491 windows.
- [x] 2.2 Verify deferred or explicit CANCEL, 487 before execution and success after execution.
- [x] 2.3 Verify full Pion SDP across initial and modification exchanges in both directions, including mixed forms, active version and port changes and prior descriptions after failure.

## 3. Completion

- [x] 3.1 Complete formatting, bounded tests, race, vet, build, OpenSpec and applicable local platform verification.
- [x] 3.2 Complete independent code and protocol reviews and resolve findings.
- [x] 3.3 Record requirement and test evidence for synchronization and archive.
