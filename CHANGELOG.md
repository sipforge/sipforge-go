# Changelog

All released versions of SipForge are documented here. Versions follow
[Semantic Versioning](https://semver.org/).

## v0.1.0-rc.2 — 2027-01-02

Second public release candidate for application integration and interoperability
testing.

### Added and improved

- Add SIP over WS and WSS clients and dedicated listeners. Clients can connect
  by WebSocket URL or use SIP URI routing.
- Admit concurrent prepared UDP sends within the existing socket operation and
  byte limits while preserving cancellation and deadline ownership.
- Reduce request and response preparation allocations while preserving message
  ownership and header order.
- Add an opt-in local performance harness with resource and profile captures,
  reproducible comparisons, and independently paced TCP generators. See the
  [performance runbook](docs/performance.md) and archived measurement evidence.

### Compatibility and scope

- The minimum Go version is 1.26.0. Use keyed `Config` literals when
  migrating and write `sips:host;transport=ws` for secure SIP WebSocket
  location. A SIP URI specifying `transport=wss` now returns a route error.
- The root and both optional logging modules share the same release version.
- Local TCP measurements confirmed repeatable 40,000 OPTIONS/s on one
  connection and 60,000/s on four connections. All 1.2 million scheduled
  requests at 100,000/s succeeded, but the strict steady-end backlog threshold
  was exceeded. The absolute target saturation point remains unresolved.
- Real application integration and interoperability remain the next validation
  stage.

## v0.1.0-rc.1 — 2026-12-28

First public release candidate for application integration and interoperability
testing. The API may change before v1.0.0.

### Included

- SIP and SIPS URI handling, SIP message parsing, framing, serialization and
  typed headers, with explicit buffer ownership.
- Endpoint lifecycle, loop, UDP, TCP and TLS transports, routing and DNS resolution.
- Client and server transactions, dialogs, registration and authentication.
- INVITE sessions, SDP offer/answer, event subscriptions, presence, dialog events,
  message waiting, SIP MESSAGE, REFER transfers, Replaces and SIPREC signaling.
- Optional Zap and Zerolog logging modules with structured JSON output and trace
  correlation.

### Compatibility and scope

- Go 1.25.0 or later, MIT license.
- Module path: `github.com/sipforge/sipforge-go`.
- The application owns media, account policy and application-level routing.
- Real application integration and interoperability are the next validation stage.

See the [README](README.md), [architecture](docs/architecture.md) and
[requirement coverage](docs/coverage.md) for the documented behavior and test evidence.
