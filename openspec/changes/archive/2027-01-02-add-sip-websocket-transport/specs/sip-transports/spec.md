## MODIFIED Requirements

### Requirement: Transport type metadata and lookup

Network transport types SHALL identify their address family, protocol name, properties and default SIP port. Protocol lookup SHALL accept ASCII case variants of supported network names. Loop and loop-datagram SHALL be distinct types.

#### Scenario: Query network and local variants

- **WHEN** a caller queries UDP, TCP and TLS IPv4 and IPv6 variants, local variants, and recognized or unrecognized protocol spellings
- **THEN** network variants SHALL preserve their family, protocol and properties
- **AND** UDP SHALL be datagram, TCP SHALL be reliable, and TLS SHALL be reliable and secure
- **AND** UDP and TCP SHALL default to 5060 and TLS SHALL default to 5061
- **AND** lookup SHALL recognize the registered network names and return unspecified for family-suffixed and unknown names

#### Scenario: Query WebSocket metadata

- **WHEN** a caller queries the IPv4 and IPv6 WS and WSS types
- **THEN** both families SHALL report WS as reliable with default port 80 and WSS as reliable and secure with default port 443
- **AND** neither type SHALL be a datagram
- **AND** mixed-case WS and WSS lookups SHALL return their IPv4 types while WS6 and WSS6 names SHALL return unspecified

## ADDED Requirements

### Requirement: Dedicated SIP WebSocket listeners

An endpoint SHALL start independent WS and WSS listeners on dedicated addresses, own their sockets and expose actual and published addresses separately. A zero bind port SHALL request an available port. WSS SHALL require a valid server TLS configuration. Each listener SHALL accept HTTP/1.1 WebSocket upgrades only on its configured path, defaulting to `/`.

#### Scenario: Start both listeners

- **WHEN** the endpoint starts WS and WSS on separate ephemeral ports with different publications
- **THEN** each listener SHALL report its own bind and publication and accept its own protocol and path
- **AND** a conflicting bind or invalid server configuration SHALL fail without publishing a listener

#### Scenario: Withdraw a listener

- **WHEN** the caller closes a listener during an incomplete upgrade with another connection already established
- **THEN** new admissions SHALL stop and pending handshakes SHALL retire
- **AND** the established connection SHALL retain its independent lifetime

### Requirement: Outbound WebSocket connection acquisition

A caller SHALL be able to acquire an owned, connected transport by absolute `ws` or `wss` URL with a cancellable deadline, independently of any local listener. The client SHALL preserve the URL authority, escaped path and query for the handshake. Invalid schemes, missing hosts, fragments, user information and invalid ports SHALL fail before network activity.

#### Scenario: Use a path and query

- **WHEN** a client opens `wss://edge.example:8443/sip%2Fteam?line=2` and the server accepts
- **THEN** the server SHALL receive the specified authority and request target
- **AND** the caller SHALL receive a releasable transport with outbound direction and the observed peer

#### Scenario: Cancel during upgrade

- **WHEN** acquisition is canceled before establishment wins
- **THEN** the caller SHALL receive a cancellation error without an owned handle
- **AND** the canceled attempt SHALL release its resources and suppress late publication

### Requirement: WebSocket connection establishment order

Each endpoint SHALL serialize outbound WebSocket handshakes by resolved IP address and port, including attempts with different authorities, paths, credentials or disabled reuse. A waiting acquisition SHALL honor its own deadline and cancellation. The next eligible attempt SHALL proceed after success or failure.

#### Scenario: Coordinate concurrent attempts

- **WHEN** two names resolve to the same socket address and the first handshake stalls
- **THEN** a second attempt SHALL wait even with reuse disabled, while a different peer can progress
- **AND** canceling a waiter SHALL leave the active attempt intact
- **AND** after establishment or failure another waiter SHALL recheck reuse and proceed independently

### Requirement: SIP WebSocket handshake

Both roles SHALL require the case-sensitive `sip` subprotocol and a successful RFC 6455 handshake before reporting a connected transport or exchanging SIP. The server SHALL validate the path, Origin policy, offered protocols and any configured access policy before switching protocols. A client SHALL reject redirects, a non-101 response or any selection other than a single `sip`.

#### Scenario: Select one offered protocol

- **WHEN** an authorized client offers multiple protocols including the exact token `sip`
- **THEN** the listener SHALL return HTTP 101 with `Sec-WebSocket-Protocol: sip` and publish one inbound transport

#### Scenario: Reject a disallowed upgrade

- **WHEN** an HTTP request has the wrong path, a disallowed Origin, an invalid upgrade or no exact `sip` offer
- **THEN** the listener SHALL refuse the upgrade before HTTP 101 and before SIP dispatch

#### Scenario: Reject an invalid server selection

- **WHEN** the peer returns a redirect or an HTTP 101 with a missing, repeated, wrong-case or different subprotocol
- **THEN** acquisition SHALL fail without following the redirect, announcing connection success or sending SIP bytes

### Requirement: WebSocket handshake authentication

Applications SHALL be able to supply client cookies and HTTP authorization, inspect a bounded HTTP 401 challenge, and retry with credentials. The server SHALL allow an application to inspect cookies and authorization and reject an upgrade with an HTTP challenge. Handshake credentials SHALL be confined to their intended service. SIP authentication SHALL remain independent.

#### Scenario: Challenge and retry

- **WHEN** the listener returns 401 with a challenge and the application retries the same URL with accepted credentials
- **THEN** the first attempt SHALL report an HTTP authentication failure with the challenge available to the caller
- **AND** only the second attempt SHALL publish a transport
- **AND** a later SIP 401 SHALL reach SIP processing

### Requirement: WSS verification and WebSocket reuse

WSS SHALL verify the server certificate chain and WebSocket service identity before sending HTTP credentials or SIP. Configured client certificates, verification vetoes and TLS diagnostics SHALL follow endpoint TLS policy. Reuse SHALL require a live connection with matching role, protocol, peer, authority, resource, HTTP authentication context and TLS policy. Each acquisition SHALL grant an independent hold.

#### Scenario: Reject local verification failure

- **WHEN** the server is untrusted, its name mismatches the WebSocket host or a verification callback vetoes the connection
- **THEN** the client SHALL expose a verification failure before sending the upgrade or announcing connection success

#### Scenario: Select a TLS server name

- **WHEN** a WSS client connects to a DNS authority through a resolved address
- **THEN** it SHALL send the original WebSocket DNS name as SNI and verify that name
- **AND** an IP-literal authority SHALL require a matching IP subject alternative name and omit SNI

#### Scenario: Require a client certificate

- **WHEN** a WSS listener requires client authentication and verification fails
- **THEN** the listener SHALL report a failed acceptance and withhold the connection from SIP

#### Scenario: Isolate WebSocket connections

- **WHEN** an outbound acquisition can reuse an eligible connection and a subsequent acquisition changes path, query, authority, credentials or TLS policy, or disables reuse
- **THEN** the first acquisition SHALL share the eligible connection and the subsequent one SHALL use an independent connection
- **AND** releasing one hold SHALL preserve other live holds

### Requirement: SIP WebSocket message boundaries

Each WebSocket data message SHALL carry one complete SIP request or response. Both roles SHALL accept text and binary messages, assemble fragments within configured bounds and validate text as UTF-8. An absent Content-Length SHALL select the entire remaining body. A present Content-Length or compact `l` SHALL occur exactly once and match the body octet count. A send SHALL use text for valid UTF-8 and binary otherwise.

#### Scenario: Deliver fragmented and binary messages

- **WHEN** a fragmented text request without Content-Length and a binary response containing a final zero octet arrive in order
- **THEN** the receiver SHALL dispatch each once with the complete original bytes and independent body extent
- **AND** a control frame between fragments SHALL stay outside SIP data

#### Scenario: Reject an invalid extent

- **WHEN** a data message contains a malformed, repeated or mismatched length, a declared first message with a second message appended, or an incomplete SIP header section
- **THEN** the receiver SHALL withhold the entire data message and SHALL NOT carry bytes into the next message

#### Scenario: Apply the aggregate limit and text encoding rules

- **WHEN** a fragmented message exceeds the configured total size or a completed text message contains invalid UTF-8
- **THEN** the connection SHALL terminate without dispatching a partial or invalid message
- **AND** a valid binary SIP message with non-UTF-8 body octets on a fresh connection SHALL be accepted

#### Scenario: Send one message per submission

- **WHEN** either role sends two SIP messages, the first valid UTF-8 and the second containing a non-UTF-8 body
- **THEN** the peer SHALL observe a text message followed by a binary message with the exact respective SIP bytes

### Requirement: WebSocket frame masking

The client SHALL mask every outgoing frame with a fresh unpredictable key. The server SHALL send unmasked frames. Each receiver SHALL close the connection on a masking direction violation, including on control and continuation frames. These rules SHALL apply equally over WS and WSS.

#### Scenario: Check masking in both directions

- **WHEN** independent local peers exchange fragmented SIP messages and control traffic with each role
- **THEN** the client frames SHALL be masked and the server frames SHALL be unmasked
- **AND** an unmasked client frame or a masked server frame SHALL cause closure without SIP delivery of the affected message

### Requirement: WebSocket control and retirement

Both roles SHALL process WebSocket Ping, Pong and Close independently of SIP delivery. Graceful withdrawal SHALL stop reuse, preserve held connected use and bound the closing handshake on final retirement. A disconnect or forced shutdown SHALL stop I/O and settle admitted work exactly once. Destruction SHALL follow connection closure and final release.

#### Scenario: Interleave control traffic

- **WHEN** a peer sends Ping during a fragmented request on an open connection
- **THEN** it SHALL receive the matching Pong and the endpoint SHALL dispatch only the assembled request

#### Scenario: Close under load

- **WHEN** a peer closes or the endpoint forces retirement with writes queued and a retained handle
- **THEN** the transport SHALL report disconnection once and settle outstanding sends
- **AND** the handle SHALL remain inspectable until release but refuse further sends
