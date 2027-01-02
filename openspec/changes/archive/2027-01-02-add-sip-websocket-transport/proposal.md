# Proposal

## Why

SipForge needs to exchange SIP requests and responses with WebSocket peers, including browsers and servers that publish a specific WebSocket URL. A SIP client must be able to connect to an edge server whose host and HTTP path differ from the SIP destination.

## What Changes

- Add SIP over WS and WSS for clients and servers on IPv4 and IPv6 under [RFC 7118](https://www.rfc-editor.org/rfc/rfc7118.html) and [RFC 6455](https://www.rfc-editor.org/rfc/rfc6455.html).
- Let SipForge own dedicated WS and WSS listeners. Allow outbound use independently of a listener, with either an explicit WebSocket URL or automatic selection from the SIP next hop.
- **BREAKING** Add endpoint client defaults in `Config.WebSocket`. Applications using unkeyed `Config` literals will need to switch to keyed fields or supply the new field.
- Negotiate the `sip` subprotocol, verify the WSS service identity, and expose application authentication decisions during HTTP Upgrade.
- Preserve WebSocket message boundaries, connection identity and reliable transaction behavior through the existing endpoint, registration, dialog and subscription APIs.
- **BREAKING** Raise the minimum Go version from 1.25.0 to 1.26.0 for the workspace and all three modules. Use `github.com/coder/websocket v1.8.17` internally.
- **BREAKING** Recognize `transport=ws` in SIP routing. Reject the unsupported URI spelling `transport=wss` explicitly to prevent accidental delivery over a default transport. The secure URI form is `sips:example.org;transport=ws`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-transports` covers network types, dedicated listeners, outbound acquisition, HTTP Upgrade, WebSocket messages, ownership, limits and shutdown.
- `sip-routing` covers URI selection, service location, secure routes, explicit connections and response affinity.
- `sip-endpoint` covers sending, receiving, transaction integration and bounded teardown across the public entry points.

## Impact

The new transport fits the existing `transport`, `routing`, `signaling` and `endpoint` packages. Higher-level send paths that select their own transport need the same rules. The Go baseline affects CI, lint, dependency verification and installation guidance. The published release retains its original requirements.

This is a maintainer-requested extension to the [transport](../../../../handoff/openspec/specs/sip-transports/spec.md), [routing](../../../../handoff/openspec/specs/sip-routing/spec.md) and [endpoint](../../../../handoff/openspec/specs/sip-endpoint/spec.md) baseline. The [design](design.md) maps the applicable contracts and proposed exceptions. Scope excludes an application-mounted HTTP handler, media, registrar or proxy services, automatic reconnection and SIP Outbound flow management.
