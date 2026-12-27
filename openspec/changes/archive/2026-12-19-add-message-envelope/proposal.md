# Proposal

## Why

The URI codec can represent request targets. The next standalone layer needs to parse, edit, copy and encode a complete selected SIP envelope before the framing, typed field and transport changes consume it.

## What Changes

- Add one standalone `sip.Message` representation for borrowed parses, constructed requests and responses, and independent clones.
- Parse SIP/2.0 start lines, ordered generic headers and counted body data. Support scratch reuse, standalone status and generic field parsing, and opt-in parser diagnostics.
- Write bounded complete messages with binary bodies, generated or consistent explicit entity metadata, and application writer and duplication support. Compute a sufficient capacity without calling an application writer.
- Keep framing boundary discovery in 11, routing fields in 12, and typed entity fields, custom registration and full typed recovery in 13.

## Capabilities

### New Capabilities

- `sip-message-envelope` covers the selected SIP message envelope, ownership and bounded serialization. It implements handoff requirements 1–13, 15–17, 20–26 and 35–38 with the approved counted Go adaptations.
- `sip-header-fields` begins with generic field fallback, construction and ownership. This slice covers handoff requirements 39–42.

### Modified Capabilities

## Impact

The standalone `sip` package uses its existing URI and internal text operations. The work introduces no new dependency or Go version requirement. Local verification includes independent protocol and code reviews and the roadmap's borrowed OPTIONS parser experiment.
