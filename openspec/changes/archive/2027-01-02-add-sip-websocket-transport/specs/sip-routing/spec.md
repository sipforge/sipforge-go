## MODIFIED Requirements

### Requirement: Request transport security and selection

SIPS SHALL impose a secure hop requirement regardless of the automatic helper preference. Preparation SHALL account for the selected URI and first Route after a strict edit or local omission. An incompatible attached live transport SHALL be rejected before mutation. A first unsupported Route or absent route for a non-SIP target SHALL fail before mutating routing values.

#### Scenario: Original SIPS target through a SIP Route

- **WHEN** a caller prepares a request with an original SIPS target and a SIP next hop
- **THEN** the helper SHALL choose TLS by default, or WSS for a WebSocket next hop
- **AND** disabling automatic preference SHALL retain the secure hop requirement
- **AND** the transport admission SHALL reject a nonsecure selected transport

#### Scenario: Preserve the WebSocket protocol through secure routing

- **WHEN** an original SIPS request selects a SIP Route with `transport=ws`, including through a strict edit or a hidden Route
- **THEN** automatic preference SHALL select WSS and retain the original security requirement
- **AND** even with automatic preference disabled only a secure WebSocket connection SHALL be eligible for that WebSocket hop

### Requirement: Resolve the selected SIP SRV service

An omitted-port hostname SHALL use one transport-specific SRV owner, selecting `_sip._udp`, `_sip._tcp`, `_sips._tcp`, `_sip._ws` or `_sips._ws`. The resolver SHALL omit NAPTR. It SHALL preserve usable SRV target names, ports, priorities and weights, with concrete transport families and secure selection. Lower priorities SHALL precede higher priorities up to endpoint capacity.

#### Scenario: Retain multiple equally preferred targets

- **WHEN** two advertised targets share a priority and a third usable target has higher numeric priority
- **THEN** both earlier targets SHALL precede the third and preserve each record's metadata

#### Scenario: Discover a WebSocket service through configured DNS

- **WHEN** configured DNS locates a WS or WSS hostname with no explicit port
- **THEN** the service question SHALL use `_sip._ws` for WS or `_sips._ws` for WSS and preserve the selected WebSocket protocol
- **AND** an advertised port SHALL take precedence over the default
- **AND** missing service data eligible for address fallback SHALL use the original host and port 80 or 443 respectively
- **AND** a sole root SRV target SHALL report unavailability

## ADDED Requirements

### Requirement: WebSocket SIP URI selection

SIP next-hop selection SHALL recognize `transport=ws` case-insensitively on the selected Route or Request-URI. With that parameter, a SIP URI SHALL select WS by default and a SIPS URI SHALL select WSS. The URI spelling `transport=wss` SHALL cause an invalid-route error before mutation, location or transmission. Via transport lookup SHALL recognize both WS and WSS.

#### Scenario: Select a WebSocket hop

- **WHEN** a caller inspects `sip:edge.example;transport=Ws` and `sips:edge.example;transport=ws`
- **THEN** the first target SHALL prefer WS and the second SHALL require WSS
- **AND** both SHALL retain an unspecified port until location

#### Scenario: Preserve the ordinary defaults

- **WHEN** a caller supplies a SIP or SIPS URI without a transport parameter or explicit connection
- **THEN** ordinary built-in resolution SHALL still default to UDP for SIP and TLS for SIPS
- **AND** explicit selection of a verified WSS connection for a SIPS URI without a transport parameter SHALL be permitted

#### Scenario: Select the first Route

- **WHEN** the Request-URI has a UDP preference and the first loose Route is `<sip:edge.example:8080;transport=ws;lr>`
- **THEN** the next hop SHALL be WS at edge.example port 8080
- **AND** inspection SHALL preserve the SIP target and route set

#### Scenario: Reject the unsupported URI spelling

- **WHEN** a selected SIP or SIPS next hop contains `transport=Wss`
- **THEN** routing SHALL report an invalid route, preserve the original message and suppress lookup and delivery
- **AND** unrelated unknown transport tokens SHALL retain the existing unspecified preference

### Requirement: WebSocket service identity and address selection

Location SHALL apply the existing provider, literal, platform and configured DNS rules to WebSocket destinations. An explicit port SHALL take precedence. Without a selected service port, WS SHALL default to 80 and WSS to 443. Candidate selection SHALL preserve IP family, WebSocket protocol and security requirements. The original WebSocket authority SHALL supply the HTTP host and WSS reference identity independently of the resolved peer.

#### Scenario: Locate literal and explicit-port targets

- **WHEN** the endpoint locates a WS IPv4 literal, a WSS IPv6 literal and a WebSocket hostname with an explicit port
- **THEN** literals SHALL yield the correct family and default port without DNS
- **AND** the built-in hostname lookup SHALL bypass service discovery and retain the explicit port

#### Scenario: Preserve the authority after redirection by location

- **WHEN** SRV or a provider selects another host or address for `sips:edge.example;transport=ws`
- **THEN** WSS SHALL verify edge.example and send the corresponding Host authority while dialing the selected socket
- **AND** an incompatible provider result such as plain WS or ordinary TLS SHALL fail before transmission

### Requirement: Explicit WebSocket next hop

An explicitly selected live WebSocket transport SHALL supply the network next hop independently of the SIP destination. The endpoint SHALL still apply SIP route edits, check the selected endpoint and security, and reject incompatible transport parameters. WSS SHALL be eligible for a SIP target with an omitted transport or `transport=ws`. An explicit WebSocket URL SHALL use its own authority, port and resource independently of SIP service discovery.

#### Scenario: Send through a configured edge connection

- **GIVEN** a live transport acquired for `wss://edge.example:8443/ws`
- **WHEN** the caller selects it for a request to `sip:alice@example.org`
- **THEN** the request SHALL travel over that connection with the original Request-URI and WSS Via
- **AND** the endpoint SHALL skip address lookup for example.org

#### Scenario: Use a held inbound connection

- **WHEN** a caller selects the retained incoming connection for a new request to a compatible browser Contact under `.invalid`
- **THEN** the request SHALL use that connection without resolving the Contact host
- **AND** an expired selection SHALL fail without opening a replacement connection

#### Scenario: Reject conflicting selections

- **WHEN** a caller selects WS for SIPS, any WebSocket for an explicit TCP hop, or a foreign endpoint's connection
- **THEN** the submission SHALL fail before ownership transfer, route mutation or transmission

#### Scenario: Distinguish a default TLS preference from a required TCP hop

- **WHEN** a caller selects WSS for `sips:edge.example` and separately for `sips:edge.example;transport=tcp`
- **THEN** the former SHALL be eligible and the latter SHALL fail as an unsuitable transport
- **AND** this distinction SHALL survive repeated strict preparation, Route selection and raw URI submission

### Requirement: WebSocket response connection affinity

A structured response to a request received over WS or WSS SHALL use the exact incoming connection. A raw response SHALL require the caller to select that connection explicitly. The Via host candidate SHALL remain available for inspection only. The client SHALL accept a response without a top Via `received` parameter, including for a named sent-by.

#### Scenario: Reply to a browser request

- **WHEN** the request carries a `.invalid` sent-by and the connection is live
- **THEN** the server SHALL return the response on the incoming connection regardless of Via host, port or `rport`
- **AND** the client SHALL accept a matching response even if `received` is absent

#### Scenario: Lose the connection before responding

- **WHEN** the original connection closes and another connection to the same peer is available
- **THEN** the reply SHALL fail as transport unavailable without DNS, redial or use of the other connection
