## 1. Authenticated TLS transport ownership

- [x] 1.1 Expose immutable client policy, server settings and detached diagnostics through the existing verified socket profile.
- [x] 1.2 Implement endpoint listener, acquisition, policy-scoped reuse, and cancellation and failed-accept reporting.

## 2. Framed delivery and lifetime

- [x] 2.1 Route counted plaintext through the common bounded stream decoder and preserve secure read and closure semantics.
- [x] 2.2 Implement pending sends and established idle inline admission, single-writer ordering and authenticated failure settlement.
- [x] 2.3 Verify trusted and rejected peers, required client certificate, listener independence, frame boundaries, held shutdown and reuse on local sockets.

## 3. Verification and archive

- [x] 3.1 Run format, test, race, build, vet, OpenSpec, local platform and supported native FIPS checks.
- [x] 3.2 Complete independent code and protocol reviews and resolve findings.
- [x] 3.3 Record handoff evidence, sync and archive through the approved local workflow.
