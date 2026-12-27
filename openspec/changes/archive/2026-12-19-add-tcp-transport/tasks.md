## 1. TCP listener and connection ownership

- [x] 1.1 Implement bounded listener registration and outbound connection acquisition, including peer reuse and explicit selection.
- [x] 1.2 Implement state reporting, idle expiry, graceful and forced retirement, and endpoint shutdown integration.

## 2. Bounded ingress and transmission

- [x] 2.1 Share SIP Content-Length validation and implement bounded stream framing, per-frame metadata and shared segment ownership.
- [x] 2.2 Implement whole-send queue, ownership transfer, failure and cancellation settlement.
- [x] 2.3 Verify local IPv4 and IPv6, loopback refusal, partial and coalesced frames, frame holds, expiry, lifecycle and resource limits.

## 3. Verification and archive

- [x] 3.1 Measure active and pinned stream bytes and run Go matrix, race, formatting, vet, build and local platform checks.
- [x] 3.2 Complete independent code and protocol reviews and resolve findings.
- [x] 3.3 Record traceability and actual verification evidence for OpenSpec sync and archive.
