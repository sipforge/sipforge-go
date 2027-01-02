# sip-endpoint Specification

## Purpose
Own SIP signaling services and local module and capability configuration within an endpoint.

## Requirements

### Requirement: Independent endpoint services and automatic progress

A live endpoint SHALL own its name, timer scheduler, I/O service and parser. An omitted name SHALL use the local hostname. Setup failure SHALL unwind acquired services. Admitted one-shot timers and I/O SHALL progress automatically, including timer cancellation, resource hold release and isolated shutdown of one endpoint.

#### Scenario: Exercise two independent endpoints (handoff sip-endpoint 1–6)

- **WHEN** a caller constructs two endpoints and submits a timer and a local receive without polling either endpoint
- **THEN** the live work SHALL progress and cancellation SHALL retire pending ownership
- **AND** closing the first endpoint SHALL leave the second's services live

### Requirement: Ordered module lifecycle and traversal protection

Endpoint module registration SHALL reserve a bounded unique identity, call optional load then start, and publish only after both succeed. Failed load SHALL skip start. Failed start SHALL leave the module unpublished without inline stop or unload. Removal SHALL exclude the module from new traversals, wait for current traversals, and call stop then unload. Failure SHALL permit a retry. Endpoint close SHALL stop modules in reverse receive order and then unload them in the same order.

#### Scenario: Register, retry removal and close (handoff sip-endpoint 8–12)

- **WHEN** a module is registered, used in a protected traversal, and then removed or left to endpoint shutdown
- **THEN** life-cycle hook ordering and module identity SHALL follow the module's admission and retirement state
- **AND** failed hooks SHALL remain observable and a failed explicit removal SHALL be retryable

### Requirement: Synchronous endpoint exit

Endpoint close SHALL stop admission, retire owned services and accepted work, and then call exit registrations synchronously in registration order. Each registration SHALL run once, including separate registrations of the same hook. Repeated close SHALL preserve the terminal result.

#### Scenario: Run ordered exit hooks (handoff sip-endpoint 7, 12)

- **WHEN** a caller closes an endpoint with ordered exit hooks including a repeated hook
- **THEN** those registrations SHALL run before close returns and observe unavailable services
- **AND** a fresh endpoint SHALL have no inherited hooks

### Requirement: Separate typed endpoint capabilities

The endpoint SHALL keep independent Accept, Allow and Supported lists, initially absent. Membership SHALL compare whole entries under ASCII folding. Additions SHALL own their text and append in order. A module's removal SHALL preserve them. An oversized addition SHALL fail without partially updating the list.

#### Scenario: Observe independent capability snapshots (handoff sip-endpoint 20–22)

- **WHEN** a caller registers two entries in one capability list then releases the input and removes the module
- **THEN** the original ordered entries SHALL remain accessible
- **AND** other lists SHALL remain independent and a rejected addition SHALL preserve existing values

### Requirement: Owned request preparation

An endpoint SHALL prepare an unsent request from typed or counted text inputs with independent storage. It SHALL preserve supplied identity and Contact parameters, generate missing request identifiers and add a blank Via and default Max-Forwards. Supplied body text SHALL be owned and counted as text/plain. Invalid targets and headers SHALL fail with distinguishable errors.

#### Scenario: Prepare two independent requests (handoff sip-endpoint 23–27)

- **WHEN** a caller prepares complete requests from typed or text inputs and reuses the input storage
- **THEN** the prepared values SHALL retain the expected headers, tags, body bytes and target
- **AND** independently generated identity values SHALL be nonempty and distinct as specified
- **AND** invalid target or address syntax SHALL yield no prepared request

### Requirement: Owned response preparation and stable To tags

A response SHALL own its supplied status and reason or the default reason. It SHALL independently copy the received request's From, To, Call-ID, CSeq, Via and Record-Route rows, preserving list order. It SHALL retain an existing To tag, leave an untagged 100 response untagged and use a consistent generated tag for equivalent untagged requests in the supported ordinary response case.

#### Scenario: Prepare a response and reuse receive storage (handoff sip-endpoint 28–29)

- **WHEN** a caller prepares a response from a received request with repeated routing fields
- **THEN** the response SHALL retain the status, reason and copied fields after the receive storage is reused
- **AND** equivalent request identities SHALL produce the same generated To tag for ordinary responses

### Requirement: Prepared message reference and read-only input

Successful preparation SHALL grant one owned reference to an editable unsent message. Retaining SHALL return another handle to the same storage. Releasing a handle SHALL retire its share, and final release SHALL release the message storage. Enabled reference diagnostics SHALL keep double-release detection effective under a full record budget. Borrowed received messages used for response preparation SHALL reject edits through their concrete pointer and permit editable independent clones.

#### Scenario: Retain and release a prepared message independently (handoff sip-endpoint 25, 28 and ADR 0001)

- **WHEN** a caller retains a prepared send and releases its original handle
- **THEN** the retained handle SHALL still expose the prepared message until released
- **AND** diagnostics SHALL detect a repeated release without decrementing a second time

### Requirement: Prepared message admission onto an explicit transport

The endpoint SHALL bound explicit transport work by its registration, operation and encoded storage limits. The selected transport SHALL borrow prepared message state only after validation, ownership transfer and event admission are consistent. Reflected messages SHALL expose read-only parsed values and transport identity.

#### Scenario: Preserve the caller's handle when resources are exhausted

- **GIVEN** a prepared message, an explicit loop and insufficient resources or a closed endpoint
- **WHEN** the caller tries to submit the message
- **THEN** the submission SHALL reject without invoking receive or completion callbacks
- **AND** the caller SHALL retain the prepared reference and may retry or release it

### Requirement: Ordered endpoint receive dispatch

The endpoint SHALL visit applicable request or response hooks by ascending priority and registration order until handled. A manual traversal SHALL support an inclusive starting registration, an offset and an inclusive minimum priority. An invalid starting position SHALL return a lookup failure. Unhandled ingress without protocol handlers SHALL generate no response or forwarding, regardless of advertised capabilities.

#### Scenario: Dispatch, resume and leave a message unhandled

- **WHEN** a valid message reaches the endpoint or is manually dispatched from a valid position
- **THEN** the applicable hooks SHALL run in order and stop at the first handled result
- **AND** a missing starting registration SHALL invoke no hook
- **AND** a bare endpoint SHALL stay silent when no hook handles the message

### Requirement: Bounded retained receive state

A receive callback SHALL borrow a read-only SIP message and peer metadata. A frame hold SHALL retain the existing immutable backing within endpoint quotas without holding a transport. An owned receive clone SHALL copy read-only parsed values and metadata, retain the transport and clear module-private data.

#### Scenario: Hold or clone beyond the receive callback

- **WHEN** a caller holds a frame or clones the receive context before returning
- **THEN** both SHALL remain readable for their own lifetimes
- **AND** the clone SHALL be independently redispatchable while the endpoint is live
- **AND** failed retention SHALL leave the original borrow valid

### Requirement: Structured UDP transmit phases

The endpoint SHALL visit request or response transmit hooks in descending priority with reverse registration order for ties. Pre-encoding hooks SHALL see the selected destination and transport and may edit the message. Post-encoding hooks SHALL inspect the resulting counted bytes. A hook error SHALL stop later hooks and reject emission.

#### Scenario: Edit, inspect and veto an explicit send

- **WHEN** a pre-encoding hook adds a field
- **THEN** subsequent hooks and the final encoding SHALL observe the edit
- **AND** if an applicable hook vetoes the attempt, subsequent hooks SHALL be skipped and no datagram SHALL be sent

### Requirement: Stateless request submission

The endpoint SHALL prepare an eligible request route, locate its next hop and fill the top Via for the chosen transport. Default UDP requests SHALL include the transport's published sent-by, a magic-cookie branch and bare rport. The send SHALL enforce SIPS and preserve the original ownership on pre-admission rejection.

#### Scenario: Send OPTIONS with a prepared Via

- **GIVEN** a UDP transport with a published address and a prepared request with a blank Via
- **WHEN** the endpoint sends the request to a literal peer
- **THEN** the peer SHALL receive the counted SIP message with UDP, the published sent-by, a magic-cookie branch and bare rport

#### Scenario: Reject a TEL target without a route

- **WHEN** the caller submits a TEL request without a route
- **THEN** submission SHALL return missing route set, retain caller ownership and invoke no send completion

### Requirement: Stateless structured completion and continuation

Acceptance SHALL transfer one message reference before any completion. A supplied structured completion SHALL report immediate UDP results inline and deferred results after location or sending. A resolver failure SHALL report a terminal error. A failed request candidate SHALL advance only with continuation permission from the callback.

#### Scenario: Immediate success with independent retention

- **WHEN** a caller retaining a second reference sends a prepared request or response successfully over UDP
- **THEN** the callback SHALL run before return with local byte count, message identity and caller correlation
- **AND** the submitted reference SHALL be consumed and the retained one SHALL remain available

#### Scenario: Choose whether to continue after a failed candidate

- **GIVEN** an unavailable TCP candidate followed by an available UDP candidate
- **WHEN** the first local attempt fails
- **THEN** a callback allowing continuation SHALL enable the second attempt
- **AND** either missing callback or a refusal SHALL stop the operation

#### Scenario: Complete deferred location

- **WHEN** a provider later completes an admitted location with a usable address or an error
- **THEN** the endpoint SHALL report the resulting send or terminal resolution error through the original completion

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

### Requirement: Domain operations compose through the Go endpoint

Go applications SHALL construct authentication and registration clients in
their owning packages. Standalone routing and transport lookups SHALL use
their owning packages. The endpoint SHALL compose prepared message ownership,
reference lifetime, dispatch and forwarding.

#### Scenario: An application uses domain values with an endpoint

- **WHEN** an application prepares requests or responses with the endpoint
- **THEN** it SHALL be able to use domain wire keys, transport options and client instances directly
- **AND** route selection, request and response forwarding, and reference ownership SHALL preserve their accepted behavior

### Requirement: Go package dependency isolation

The standalone authentication, routing, transport, transaction and dialog
packages SHALL work independently of the endpoint. The root endpoint SHALL
compose their live services without importing higher-level registration or
usage packages. Optional logging adapters SHALL remain isolated in their
own modules.

#### Scenario: An external client builds the Go endpoint

- **WHEN** a client imports the root endpoint without a logging adapter
- **THEN** its dependency graph SHALL omit the optional logger and OpenTelemetry modules
- **AND** domain packages SHALL retain the accepted import direction under the Go baseline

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
