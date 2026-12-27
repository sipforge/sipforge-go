# Tasks

## 1. Policy and transaction support

- [x] 1.1 Add atomic endpoint advertisement and per-session negotiation. Verify all three initial policies and unsent 420 and 421 rejections.
- [x] 1.2 Add the exact PRACK dialog filter and reliable provisional replay capture. Verify matching ownership, actual encoded bytes and rejection before admission.

## 2. Reliable INVITE exchanges

- [x] 2.1 Implement UAS sequence, bounded progressive queue and retransmission. Verify consecutive RSeq, original deadlines, 504 and success gating.
- [x] 2.2 Implement UAC dialog-specific PRACK and bounded gap handling. Verify duplicate suppression, ordered acknowledgment and independent outcomes.
- [x] 2.3 Settle matching and unmatched PRACK in ordinary transactions. Verify missing, stale and wrong RAck, replay, CANCEL and PRACK after INVITE success.
- [x] 2.4 Integrate offered, offerless and subsequent PRACK SDP. Verify both Pion peers and placements, confirmation with bodyless success and ACK, and compatible ordinary preview.

## 3. Completion

- [x] 3.1 Run format, uncached tests, race, vet, build, OpenSpec and applicable local platform verification.
- [x] 3.2 Complete independent code and protocol reviews and verify corrections.
- [x] 3.3 Update documentation and record actual results and handoff coverage before synchronization and archive.
