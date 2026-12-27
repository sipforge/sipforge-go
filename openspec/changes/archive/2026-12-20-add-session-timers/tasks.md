# Tasks

## 1. Policy and negotiation

- [x] 1.1 Add timer policy, wire fields and strict codec tests, including compact spelling, defaults and range validation.
- [x] 1.2 Integrate initial and in-dialog negotiation, advertised support and prepared 420, 421 and 422 outcomes. Check actual wire fields and transaction time anchors.
- [x] 1.3 Add exact initial 422 retry with fresh identity and rollback. Verify both successful retry and second 422.

## 2. Dialog maintenance

- [x] 2.1 Schedule local refresh and remote expiry from actual success, fence stale work and expose independent stop.
- [x] 2.2 Send bodyless UPDATE or unchanged offered re-INVITE, learn per-dialog minimums and retry a scheduled 422 once.
- [x] 2.3 Verify real transactions under controlled time, role changes, expiry Reason and single disconnection, preserved media and independent ACK handling.

## 3. Completion

- [x] 3.1 Run applicable local format, tests, race, vet, build, OpenSpec, fuzz and platform verification.
- [x] 3.2 Complete independent code and protocol reviews and verify corrections.
- [x] 3.3 Record requirement evidence, synchronize and archive.
