# SIP Signaling Clean-Room Handoff

This package defines the target behavior for an independent Go implementation of a SIP stack. The requirements and scenarios live under [OpenSpec capabilities](openspec/specs). The [public standards index](STANDARDS.md) groups the protocol and format references by capability.

## Capability guide

| Area | Start with |
| --- | --- |
| Runtime and network foundations | [Runtime lifecycle](openspec/specs/runtime-lifecycle/spec.md), [timers](openspec/specs/timer-scheduling/spec.md), [addresses](openspec/specs/network-addresses/spec.md), [network I/O](openspec/specs/network-io/spec.md), [TLS](openspec/specs/secure-sockets/spec.md), [DNS messages](openspec/specs/dns-messages/spec.md) and [resolution](openspec/specs/dns-resolution/spec.md) |
| Signaling representation | [URIs](openspec/specs/sip-uris/spec.md), [message envelopes](openspec/specs/sip-message-envelope/spec.md), [header fields](openspec/specs/sip-header-fields/spec.md) and [multipart](openspec/specs/sip-multipart/spec.md) |
| SIP core | [Transports](openspec/specs/sip-transports/spec.md), [routing](openspec/specs/sip-routing/spec.md), [endpoint](openspec/specs/sip-endpoint/spec.md), [authentication](openspec/specs/sip-authentication/spec.md), [non-INVITE transactions](openspec/specs/sip-non-invite-transactions/spec.md), [INVITE transactions](openspec/specs/sip-invite-transactions/spec.md) and [dialogs](openspec/specs/sip-dialogs/spec.md) |
| SIP session and registration usages | [Registration](openspec/specs/sip-registration/spec.md), [INVITE sessions](openspec/specs/sip-invite-sessions/spec.md), [INVITE extensions](openspec/specs/sip-invite-extensions/spec.md), [transfer](openspec/specs/sip-transfer/spec.md), [session recording](openspec/specs/sip-session-recording/spec.md) and [SIP NAT integration](openspec/specs/sip-nat-integration/spec.md) |
| Events and messaging | [Subscriptions](openspec/specs/sip-event-subscriptions/spec.md), [publication](openspec/specs/sip-event-publication/spec.md), [presence](openspec/specs/sip-presence/spec.md), [dialog events](openspec/specs/sip-dialog-events/spec.md), [message waiting](openspec/specs/sip-message-waiting/spec.md), [composition](openspec/specs/sip-message-composition/spec.md) and [MESSAGE](openspec/specs/sip-message-requests/spec.md) |
| Shared representation utilities | [Text](openspec/specs/text-utilities/spec.md), [XML](openspec/specs/xml-utilities/spec.md) and [integrity and encoding](openspec/specs/integrity-utilities/spec.md) |

Use requirements with their stated profile conditions. The profiles specify observable behavior and leave backend selection to the implementation. Specialized capabilities refine the shared transaction, dialog and message contracts at the points described in their scenarios. Where a capability defines a policy or media input, the application or external service supplies that input. This includes account policy, media traversal and recording media operations.

## Interoperability dependencies

Use Pion SDP for full session descriptions. Exercise accepted full documents produced by Pion SDP and parse the emitted full documents with Pion SDP. Verify protocol-relevant session fields and media attributes in both directions. Trickle ICE INFO fragments use their own package format.

| Dependency | Verified version | SIP interface |
| --- | --- | --- |
| [Pion SDP](https://pkg.go.dev/github.com/pion/sdp/v3@v3.0.20) | v3.0.20 | Full SDP in INVITE, applicable extension and recording exchanges, including ICE attributes |
| [Pion ICE](https://pkg.go.dev/github.com/pion/ice/v4@v4.2.7) | v4.2.7 | Media credentials and candidates supplied for full SDP and Trickle ICE fragments |
| [Pion STUN](https://pkg.go.dev/github.com/pion/stun/v3@v3.1.5) | v3.1.5 | External address and port input to SIP UDP publication and server-reflexive candidate information |
| [Pion TURN](https://pkg.go.dev/github.com/pion/turn/v5@v5.0.9) | v5.0.9 | Relay candidate data supplied through the media interface |

Run `openspec validate --all --strict --no-interactive` from the package root to check the specifications.
