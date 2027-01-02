## MODIFIED Requirements

### Requirement: Stateless response routing

The endpoint SHALL submit a response using a live immediate route or the owned host candidate derived from the received request. WS and WSS SHALL require the original live connection. An IPv4 symmetric UDP response SHALL use the socket and peer of the request. A UDP host route SHALL use the selected Via host and advertised port. Combined response preparation and sending SHALL preserve source fields and counted body ownership.

#### Scenario: Follow the observed or advertised response port

- **WHEN** the caller submits responses for UDP requests with and without symmetric rport routing
- **THEN** an immediate response SHALL use the receiving socket and actual peer port
- **AND** a host response SHALL use the advertised Via port
- **AND** the sent response SHALL retain its prepared Via rows

#### Scenario: Prepare and send with extra fields and body

- **WHEN** the caller submits a combined response for a received request with a status, extra field and counted body
- **THEN** the peer SHALL receive those values while the source header list remains intact

#### Scenario: Respond after a WebSocket disconnect

- **WHEN** a caller uses a cloned receive context to submit a response after the receiving WebSocket has disconnected
- **THEN** the endpoint SHALL reject before accepting the prepared response and SHALL NOT attempt a host route

#### Scenario: Reject substitution of a live connection

- **WHEN** a caller prepares a response from one WebSocket request and attempts direct or routed submission on a different live connection to the same peer
- **THEN** the endpoint SHALL reject the substitution before transferring the prepared reference
- **AND** the caller SHALL still be able to submit on the original connection while it is live

### Requirement: Counted raw endpoint submission

Raw submission SHALL send exact counted bytes without structured transmit callbacks. Explicit immediate success SHALL return a count without a callback. Pending explicit work SHALL complete once. Raw URI submission SHALL report immediate or deferred completion if supplied and use SIP location unless an explicit WebSocket supplies the hop. Pending URI work SHALL own its bytes from acceptance. WebSocket data SHALL be a single valid SIP message.

#### Scenario: Send raw bytes to explicit UDP and pending TCP

- **WHEN** counted bytes containing zero are submitted to explicit UDP and TCP peers
- **THEN** UDP SHALL return success inline without a callback
- **AND** a pending TCP connection SHALL report its local byte count once after completion
- **AND** neither send SHALL invoke structured transmit hooks

#### Scenario: Raw URI success, rejection and deferred cancellation

- **WHEN** raw bytes are submitted through a SIP URI
- **THEN** an accepted immediate IPv4 UDP result SHALL invoke completion before return
- **AND** an unsupported TEL URI SHALL be rejected without a completion
- **AND** a deferred lookup SHALL use a detached copy of the input
- **AND** resolution failure SHALL report an error once without sending any bytes

#### Scenario: Preserve one raw SIP message

- **WHEN** a caller sends one complete SIP request containing binary data over WS or WSS through an explicit transport or a SIP URI
- **THEN** exactly the supplied SIP bytes SHALL reach the peer within one WebSocket message, bypassing structured hooks
- **AND** non-SIP bytes or an extent inconsistent with a declared length SHALL fail without transmission

#### Scenario: Require the caller to identify the original connection for a raw reply

- **WHEN** a caller submits a raw response over WebSocket without an explicit receiving transport
- **THEN** the endpoint SHALL refuse automatic acquisition for the response
- **AND** when the caller identifies the live original connection the endpoint SHALL send only on that handle

## ADDED Requirements

### Requirement: WebSocket endpoint delivery

Endpoint sends SHALL support both an explicitly selected WebSocket and automatic acquisition for a WebSocket next hop without a local listener. Automatic connections SHALL use the configured HTTP path, defaulting to `/`. Structured sends SHALL apply normal transmit hooks and generate WS or WSS in the top Via when the endpoint fills it. Ingress SHALL expose the connection, direction, observed peer and exact SIP bytes through normal receive dispatch.

#### Scenario: Exchange OPTIONS in both directions

- **WHEN** one endpoint sends OPTIONS using automatic URI selection and the peer sends a request back over its accepted connection
- **THEN** each request and response SHALL pass through the corresponding SIP hooks in order with the actual protocol and peer
- **AND** each receiver SHALL be able to retain a frame and clone a receive context under the endpoint limits

#### Scenario: Reuse the resolved WebSocket candidate in higher-level sends

- **WHEN** a provider or SRV lookup selects a different address for an automatic WSS dialog or subscription request
- **THEN** each request SHALL use its selected candidate without a second location operation
- **AND** the handshake SHALL retain the original service authority for Host, SNI and verification

#### Scenario: Reject a transport attempt before transfer

- **WHEN** a pre-admission transmit hook vetoes a direct WebSocket send or the outbound queue has reached its limit
- **THEN** the caller SHALL retain the prepared handle and no completion SHALL fire

#### Scenario: Fail after acceptance

- **WHEN** a routed send is accepted and the upgrade fails on the only candidate
- **THEN** the endpoint SHALL report one local transport failure, release the accepted reference and emit no SIP bytes or synthetic SIP status

#### Scenario: Continue after a failed upgrade

- **WHEN** the first automatic stateless upgrade fails before any SIP write and another compatible candidate is available
- **THEN** only an affirmative continuation decision from the callback SHALL allow the next attempt
- **AND** a pinned connection or a started SIP write SHALL preclude that continuation

### Requirement: WebSocket transaction and usage integration

Both transaction roles SHALL treat WS and WSS as reliable transports. Transaction replies, retries within a live authenticated exchange and dialog requests using a pinned WebSocket SHALL preserve the applicable connection and secure route. Failure of a required flow SHALL propagate to the owner without silently replaying a request on a replacement flow.

#### Scenario: Register through an edge server

- **WHEN** a registration client selects a WSS URL with a different SIP registrar domain and receives a SIP authentication challenge
- **THEN** the authenticated REGISTER and a scheduled refresh using that selection SHALL use the live connection with a WSS Via
- **AND** the transaction SHALL use reliable timers and suppress periodic request retransmissions

#### Scenario: Establish and end a dialog

- **WHEN** an INVITE succeeds over a selected WebSocket and the dialog retains that selection for ACK and BYE
- **THEN** the peer SHALL receive the messages over the selected connection and responses SHALL use their receiving connection
- **AND** reliable transaction timers SHALL apply while the normal INVITE success and ACK handling remain in effect

#### Scenario: Acknowledge a failed INVITE

- **WHEN** an INVITE over WS or WSS receives a matching 486
- **THEN** the client transaction SHALL send its failure ACK over the original connection
- **AND** the server SHALL retain Timer H while awaiting ACK and omit periodic Timer G retransmissions

#### Scenario: Retain a selected connection through subscription handling

- **WHEN** a subscription uses a selected compatible WebSocket and the peer sends NOTIFY on it
- **THEN** both endpoints SHALL correlate the exchange and deliver its responses on the same connection

### Requirement: Bounded WebSocket endpoint lifetime

The endpoint SHALL bound simultaneous handshakes, headers, message storage, retained frames, queued sends and I/O deadlines. Each admitted pending send SHALL settle once in order with a local SIP byte count and a distinct error. Closure SHALL cancel pending acquisition, interrupt owned I/O, retire upgraded connections and drain callbacks. Diagnostics SHALL exclude credentials, URLs, peer-supplied reason strings and message contents.

#### Scenario: Bound handshake and send pressure

- **WHEN** a peer stalls during upgrade or delivery while the configured limits are reached
- **THEN** further work beyond capacity SHALL be refused and timed-out work SHALL release its reservations
- **AND** accepted work SHALL retain exactly one completion and a successful send SHALL count only SIP bytes

#### Scenario: Close during admission and delivery

- **WHEN** endpoint closure races with upgrade, cancellation and pending sends
- **THEN** late connections SHALL be closed without publication and each pending operation SHALL settle once
- **AND** repeated closure SHALL preserve the terminal result, retained frames SHALL remain readable and owned connection workers SHALL exit

#### Scenario: Process control frames during a slow receive callback

- **WHEN** a SIP hook holds the first message while a second message and a Ping arrive within the receive budget
- **THEN** the peer SHALL receive Pong before the first hook returns and the second hook SHALL wait for the first
- **AND** in a separate run a peer Close SHALL be processed while the first hook is blocked
- **AND** exceeding receive capacity SHALL retire the connection and release queued storage without blocking control processing indefinitely

#### Scenario: Ignore a late authorization decision

- **WHEN** cancellation, handshake timeout or closure wins before the authorization hook returns approval
- **THEN** the attempt SHALL stop waiting and refuse to publish the connection
- **AND** the callback SHALL count against its concurrency limit until it returns

#### Scenario: Observe failures safely

- **WHEN** HTTP authentication, TLS verification, a protocol error or a peer close fails an operation
- **THEN** logging SHALL remain opt-in and expose only classified outcomes and approved metadata
