# Changelog

All released versions of SipForge are documented here. Versions follow
[Semantic Versioning](https://semver.org/).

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
