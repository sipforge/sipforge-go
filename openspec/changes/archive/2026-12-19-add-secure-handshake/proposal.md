# Proposal

## Why

SIP over TLS needs authenticated connection establishment with explicit configurable identity, trust, and application policy. The endpoint must bound negotiation and verification work independently of caller progress.

## What Changes

- Add internal TLS client and server policies over Go TCP sockets with configurable trust roots, reference identity, SNI, local credentials, versions, TLS 1.2 suites and mTLS.
- Expose counted handshake ownership, ready or pending completion, local outcomes, negotiated settings and diagnostic snapshots.
- Bound handshake time and verification hook concurrency. Authenticate a connection before making it available for SIP traffic.
- Record the Go disposition of legacy reporting-only establishment and native timer and socket options.

## Capabilities

### New Capabilities

- `secure-sockets` covers configured TLS establishment and certificate information.

### Modified Capabilities

None.

## Impact

Adds internal TLS transport foundations for [secure-sockets 1–18](../../../../docs/coverage.md#secure-sockets). Plaintext I/O, transport publication and SIP routing follow in their owning changes. Uses only `crypto/tls`, `crypto/x509` and existing SipForge socket ownership.
