## Context

The [secure-sockets handoff](../../../../handoff/openspec/specs/secure-sockets/spec.md) specifies local TLS outcomes and certificate diagnostics. The [Go network adaptations](../../../../docs/go-requirements.md#network-boundaries) establish endpoint-owned deadlines and Go backend support. The maintainer directed that verification be configurable. The Go profile configures trust roots, reference identity, SNI, local credentials, mutual TLS and an additional verification callback. A client stream is published only after both certificate-chain and reference-identity checks pass. Configured peer authentication and application veto always apply before the local success result.

## Goals / Non-Goals

- Establish authenticated TLS over the registered Go TCP backend and retain independent local outcomes.
- Preserve typed attempt identity, configured settings, actual negotiation results, and bounded per-side status information.
- Bound pending verification even when caller code stalls.
- Defer plaintext operations and SIP wire integration to 22 and 29. Use standard-library implementations and retain the Go module baseline.
- Establishment cleanup and forced retirement close the owned TCP registration. Change 22 owns orderly TLS shutdown of streams together with plaintext I/O admission, and distinguishes that shutdown from cancellation and transport failure.

## Decisions

### Policy and authentication

`TLSOptions` covers the default TLS 1.2–1.3 range, optional supported TLS 1.2 cipher suite IDs, ten-second default handshake timeout, whole-data mode and callback policy. Reject unsupported bounds, selections with no permitted protocol and invalid durations or callback policy. Go chooses TLS 1.3 suites and the order of TLS 1.2 suites. Supported TCP families follow the explicit Go network at listen and dial. Whole-data mode forces serial dispatch. Accept and connect each admit one operation. Policy construction copies mutable settings, trust roots, public credentials and certificate DER. A private key and function remain caller implementations with an immutability and concurrency contract.

`NewTLSClientPolicy(TLSClientOptions)` accepts common options through an embedded `TLSOptions`, `Roots *x509.CertPool`, `ExpectedIdentity string`, `ServerName string`, `Certificate *tls.Certificate` and `Verify TLSVerifyFunc`. A nil root pool selects system trust. Require an explicit DNS or IP identity. A DNS SNI value is separate from the reference; empty and literal IP omit the extension. Certificate matching uses DNS SAN or IP SAN, no common-name fallback, and allows one entire leftmost wildcard with two or more suffix labels. The client must validate the server chain for server-auth usage using Go x509 and the configured roots. An expected identity with no certificate match rejects publication. With client credentials configured, reference verification also gates disclosure of those credentials. With no client credentials configured, reference validation may run after the backend handshake but before stream publication, allowing the two peers to observe separate local outcomes.

Go FIPS mode and BoringCrypto builds preserve native TLS verification. The configured DNS SNI must agree with the reference, or an IP reference must omit SNI. Reject a policy that cannot express its SNI and reference identity through native verification.

`NewTLSServerPolicy(TLSServerOptions)` accepts embedded common options, `Certificate tls.Certificate`, `ClientRoots *x509.CertPool`, `RequireClientCertificate bool` and `Verify TLSVerifyFunc`. Explicit roots enable standard optional authenticated client certificates. Requiring them demands a trust pool and verifies client-auth usage. Server identity, client identity if actually selected, and peer leaf certificates are summarized without retaining handshake data indefinitely. Disable session resumption to ensure a complete exchange and fresh policy decision per stream.

### Ownership and bounded verification

`NewTLSHandshakes(*IOService, int)` returns a manager with the verification work limit. `Dial(ctx, policy, network, remote, local, mode, done)` and `TLSListener.Accept(ctx, mode, done)` return `(*TLSAttempt, TLSResult, bool, error)`. The bool reports pending and the final error reports rejection before admission. An admitted inline operation returns the local outcome as `TLSResult` without invoking the completion. An admitted async operation reports one `TLSCompletion func(*TLSAttempt, TLSResult)`. `TLSAttempt.Cancel()` uses the I/O operation claim, and `Info()` returns an owned snapshot. `Listen(policy, network, local)` returns a listener with `Addr()`, `Close()` and `Done()`. A successful result transfers a separate `TLSStream` with `Info()`, `Close()` and `Done()`. The I/O service retains shutdown ownership of its raw TCP registrations. Close of a listener cancels its pending accept and any handshake under that accept. Established child streams have separate registrations and survive listener closure.

Time spent in TCP connect or waiting for Accept honors the caller context and service retirement. A separate bounded handshake context spans negotiation and verification. The configured `TLSVerifyFunc func(context.Context, TLSInfo) error` receives an independent local snapshot with a manager-scoped `AttemptID` and `Established=false`. Its error vetoes a connection. On a credentialed client, the hook runs after mandatory server verification and before local certificate selection. On listeners and trust-only clients, it can run after the backend handshake while the local attempt is pending. Local cryptographic and policy results are claimed before the user completion. A bounded worker runs the verification function without a shared transport lock, and remains charged until it returns, including after cancellation or timeout. When the bound is exhausted a new callback request fails locally. A late return has no access to the stream or its result. Callers must bound their callback work and may use a context for its lifetime.

### Diagnostics and compatibility

`TLSInfo` includes an opaque attempt identity, local role and endpoints, configured and negotiated versions, negotiated cipher, effective SNI, certificate summaries, verification flags and local establishment state. Snapshots are safe to inspect independently; any certificate slices belong to the snapshot. `TLSVerificationError` gives typed trust, identity and application verification failures with an underlying cause. `TLSVerificationStatus.Messages(dst)` writes only to the caller's capacity. Failed results deliver diagnostics on their attempt and no stream. System, network, TLS and context causes remain available to errors.Is or errors.As where applicable.

The Go profile replaces the disabled enforcement defaults and reporting-only establishment cases in handoff 2, 12 and 15 with configured trust and identity plus terminal diagnostics. For handoff 3, the owner manages the deadline without a caller-serviced scheduler. For 1 and 11, represent Go's contiguous supported version range, negotiated version and cipher separately. Subsequent SIP transport work uses this verification policy.

## Risks / Trade-offs

- A peer can report its own local result before the other side finishes identity or application policy checks. No failed client attempt releases a stream or sends SIP payload.
- An application hook can ignore cancellation. Its independent worker stays charged against the fixed limit until it returns and may outlive socket retirement.
- Passing custom private keys, cert-pool constraints or verification functions introduces caller-owned code. These inputs must remain concurrency-safe and callers must honor their documented lifecycle contracts.
