# Tasks

## 1. Compatibility and dependency baseline

- [x] 1.1 Record the reviewed scope and proposed exceptions in the architecture, roadmap and coverage matrix. Verify links to RFC 7118 and the transport, routing and endpoint handoff requirements listed in [design.md](design.md). Mark new rows in progress until tests supply evidence.
- [x] 1.2 Set Go 1.26.0 in the root, both logging modules and workspace. Update CI to 1.26.x and 1.27.x and align the shared lint target and binary. Verify all three modules build and lint with the minimum series using `GOWORK=off` and `GOTOOLCHAIN=local`.
- [x] 1.3 Add and verify `github.com/coder/websocket v1.8.17` in the root graph. Check the version, checksum, ISC notice and transitive requirements with `go mod verify` and `go list -m all`. Document the new minimum and migration in English, distinguishing the published candidate from development.

## 2. Transport metadata and routing policy

- [x] 2.1 Append the four WS and WSS types and public aliases. Extend metadata and lookup tests for both families, reliability, security, ports, mixed case, unknown names and preservation of existing values. Update GoDoc.
- [x] 2.2 Separate SIP URI selection from Via lookup. Test `transport=ws`, rejected `transport=wss`, ordinary defaults, strict and loose routes, hidden routes, security overrides and unchanged messages on rejection. Pair bare SIPS with explicit TCP over SIPS for pinned WSS, repeated strict preparation and raw URI submission.
- [x] 2.3 Extend platform, literal, provider and configured DNS location. Use local DNS fixtures to assert exact SRV questions, explicit port bypass, family, priority, fallback, root unavailability, absence of NAPTR and rejection of incompatible candidates. Document the service selection profile.

## 3. WebSocket connections and HTTP Upgrade

- [x] 3.1 Add the private WebSocket integration and validate path, URL, publication, timeouts, framing budgets and authentication fields. Test rejection before network activity, including malformed ports, user information, fragments and conflicting TLS options. Recheck module tidiness with actual imports.
- [x] 3.2 Implement dedicated `StartWS` and `StartWSS` listeners and their close contracts. Test independent binds, ephemeral addresses, publication, missing credentials, conflicts, withdrawal during upgrade and established connection survival. Compile a listener example.
- [x] 3.3 Enforce the HTTP/1.1 and exact `sip` handshake rules for both roles. Test raw local upgrade peers for missing, case-variant, repeated and multiple offered protocols, wrong paths, HTTP redirects, absent and disallowed Origin values, handshake deadlines and bounded headers.
- [x] 3.4 Implement and document the server authorization callback, client credential options and typed HTTP failures. Test cookie access, challenge capture, an authorized retry, a separate SIP challenge and cancellation during authorization. Verify worker accounting through late approval, suppression of late publication and safe diagnostics.
- [x] 3.5 Connect WSS to existing TLS verification and reporting. Use local trust roots to test DNS SNI, IP SAN, SRV authority preservation, name mismatch, trust failure, required client certificates and verifier veto. Prove rejected peers see no SIP and failed client verification sends no HTTP credentials.
- [x] 3.6 Implement `AcquireWebSocket` by URL independently of listener startup. Test escaped resource and query preservation, configured resolver use, connection identity, cancellation before publication, release and a successful client-only example.
- [x] 3.7 Serialize establishment by resolved peer across aliases and disabled reuse. Use barriers to verify a canceled waiter, a failed first attempt, reuse after success and progress for unrelated peers. Check isolation by authority, resource, Origin, credentials, security policy and direction.
- [x] 3.8 Share bounded candidate acquisition between endpoint and higher-level clients. Test `AcquireWebSocketCandidate` with a preselected address, original authority, invalid transport, canceled operation and late success. Assert it never invokes a second lookup.

## 4. Message delivery and lifetime

- [x] 4.1 Verify client and server masking against independent local peers over WS and WSS. Add the bounded client-side frame header check described in the design. Test split and coalesced headers, extended lengths, data buffered with 101, control and continuation frames and closure on wrong masking. Fuzz the header checks with a bounded run.
- [x] 4.2 Implement bounded message assembly and SIP extent validation. Test fragmented text, binary bodies with final zero, UTF-8 across fragments, omitted and compact length, invalid or repeated counts, excess bytes and aggregate limits. Check held frames and receive clones through subsequent reads and closure.
- [x] 4.3 Integrate ordered writes, exact raw SIP validation and structured hooks. Verify text or binary selection over the entire payload, SIP byte counts, unchanged raw bytes, caller ownership after rejection, FIFO delivery and a single result per accepted operation under cancellation and write failure.
- [x] 4.4 Tie Ping, Pong, Close, idle expiry, forced retirement and graceful withdrawal into endpoint lifetime. Verify control traffic during fragments, blocked shutdown, final hold release, callback order and reclamation of registration, operation and byte budgets under the race detector. Document connection and frame ownership.
- [x] 4.5 Separate ordered SIP dispatch from WebSocket reads. Hold a receive hook behind a barrier and verify Pong and Close progress, FIFO dispatch, overflow retirement and storage reclamation before and after releasing the hook.

## 5. SIP delivery and higher-level integration

- [x] 5.1 Wire explicit connection selection and automatic acquisition through normal request paths. Verify OPTIONS in both directions, the configured and default paths, Via generation, differing SIP and URL hosts, rejected downgrades and callback-controlled continuation only before a write on unpinned routes. Compile examples for both client modes.
- [x] 5.2 Keep replies on the exact incoming connection. Test direct, stateless, transaction and delayed cloned responses, named Via without `received`, a browser `.invalid` Contact and two live connections to one peer. Verify rejection of substituted handles and automatic raw replies, and zero fallback lookups or redials after loss.
- [x] 5.3 Exercise REGISTER, SIP authentication retry and scheduled refresh with a pinned WebSocket. Use controlled timers to verify reliable non-INVITE behavior, cancellation, terminal failure on flow loss and release of registration holds.
- [x] 5.4 Integrate INVITE and dialog selection. Test a successful INVITE, ACK and BYE, failure ACK on the original connection, Timer H without G and retained reliable success deadlines. Exercise a changed target and verify route security before reuse.
- [x] 5.5 Extend the subscription transport path and test SUBSCRIBE and NOTIFY with replies on the selected flow. Verify shutdown and lost-selection cleanup. Document how callers retain inbound connections for new requests and handle a disconnect.
- [x] 5.6 Exercise automatic dialog and subscription sends through a provider and SRV. Assert one location per request, the selected socket address and original Host, SNI and certificate identity through `AcquireWebSocketCandidate`.
- [x] 5.7 Update the README, changelog, API documentation and coverage evidence for each new behavior. Build the examples externally with the workspace disabled and check that the root dependency graph still excludes optional logging backends and OpenTelemetry.

## 6. Integrated verification

- [x] 6.1 Check changed Go files with `gofmt -l`. In each module run `go build ./...`, `go vet ./...`, `go test -count=1 -timeout=3m ./...` and `go test -race -count=1 -timeout=5m ./...` with workspace disabled on Go 1.26 and 1.27. Run the shared lint profile and record actual results and limitations.
- [x] 6.2 Run `openspec validate add-sip-websocket-transport --strict` and `openspec validate --all --strict`. Review the complete diff, package dependencies and lifecycle with independent code and protocol reviewers. Resolve blocking findings, rerun affected checks and record review-ready status only with passing evidence.
