# Design

## Context

UDP attachment and restart already distinguish the bound socket and the published address. Ordinary REGISTER uses the Via defaults of the selected transport and an independent application Contact. The registration result has a borrowed response view during its callback.

## Goals / Non-Goals

Exercise the mapped behavior through real registered transports on loopback. Keep externally discovered values and per-request routing evidence separate. Applications own mapping discovery and refresh policy.

## Decisions

Use `UDPOptions.Published` on `AttachUDP` and `UDPRestartOptions.Published` on a serialized retained-socket restart. The transport's actual endpoint remains the source of outgoing packets. Default Via sent-by uses the current publication at transmission. An explicit `RegistrationClient.SetViaSentBy` applies to its selected transport. Independently supplied registration Contact is carried through both publications.

Add `ViaReceived netip.Addr` and `ViaRPort uint16` to `RegistrationResult`. Read the first typed Via only, as reported by a matched final response. A missing or invalid reported IP leaves ViaReceived invalid. A missing or bare rport leaves ViaRPort zero. The values are available independently, live beyond the callback and are never inputs to Contact, Via overrides, transport publication or the next REGISTER. Local failures without a response leave both values zero.

Use the existing response route derived from the first incoming Via annotated by the transport's real observation. Test stateful UDP response from the bound socket using an explicitly different published host and port. For bare rport and no maddr, return received and rport and send to the requester from the receiving socket. [RFC 3261 §18.2](https://www.rfc-editor.org/rfc/rfc3261.html#section-18.2) · [RFC 3581 §4](https://www.rfc-editor.org/rfc/rfc3581.html#section-4)

## Risks / Trade-offs

Publication is signaling metadata under application policy. A registrar's Via report is per-response data. The verified symmetric response profile uses a concrete bind address. With a wildcard bind the operating system selects the outbound source address on the receiving socket. A local loopback peer exercises packet endpoints and wire semantics.
