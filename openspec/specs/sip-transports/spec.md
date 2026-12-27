# sip-transports Specification

## Purpose
Define transport metadata and delivery outcomes for SIP messages moving between prepared endpoint state and local or network receive paths.

## Requirements

### Requirement: Transport type metadata and lookup

Network transport types SHALL identify their address family, protocol name, properties and default SIP port. Protocol lookup SHALL accept ASCII case variants of supported network names. Loop and loop-datagram SHALL be distinct types.

#### Scenario: Query network and local variants

- **WHEN** a caller queries UDP, TCP and TLS IPv4 and IPv6 variants, local variants, and recognized or unrecognized protocol spellings
- **THEN** network variants SHALL preserve their family, protocol and properties
- **AND** UDP SHALL be datagram, TCP SHALL be reliable, and TLS SHALL be reliable and secure
- **AND** UDP and TCP SHALL default to 5060 and TLS SHALL default to 5061
- **AND** lookup SHALL recognize the registered network names and return unspecified for family-suffixed and unknown names

### Requirement: Explicit transport send outcomes

An explicit submission SHALL distinguish rejection, immediate local success and pending completion. A pending completion SHALL preserve the message's associated callback context and report a nonnegative local byte count and a distinct error. Inline outcomes SHALL return without invoking the send completion callback.

#### Scenario: Submit to an explicit transport

- **WHEN** the caller submits immediate or pending work to the selected transport
- **THEN** rejection SHALL keep the caller's prepared reference and deliver no receive or send completion callbacks
- **AND** admission SHALL transfer that reference before delivery
- **AND** pending completion SHALL deliver exactly one supplied callback with the associated send context

#### Scenario: Cancel a pending send or omit its callback

- **WHEN** cancellation wins before the local send result or the caller omits its completion callback
- **THEN** the endpoint SHALL retire the admitted work once and preserve any applicable result
- **AND** cancellation after a successful local result SHALL leave its deferred reflection eligible

#### Scenario: Reject a request without a wire-ready Via

- **WHEN** a caller submits a prepared request with an absent, empty or invalid Via
- **THEN** the submission SHALL reject before transfer
- **AND** the caller SHALL be able to correct the request and retry

### Requirement: Endpoint-owned datagram loop

An endpoint SHALL start a datagram loop with a borrowed startup handle and allow explicit retention while registered. It SHALL reflect encoded SIP on the same transport and endpoint by default. Local ingress SHALL expose its transport and the absence of a network peer.

#### Scenario: Reflect inline then withdraw the loop

- **GIVEN** a live endpoint and started default datagram loop
- **WHEN** the caller sends valid SIP and then retains the transport and withdraws it
- **THEN** reflection SHALL deliver the message before the successful send returns
- **AND** startup SHALL create no caller release obligation
- **AND** withdrawal SHALL prevent new acquisitions while existing ownership remains valid until release
- **AND** receive identity SHALL distinguish the selected loop from another loop on the same endpoint

### Requirement: Independent loop delivery controls

A datagram loop SHALL configure receipt and send completion delays independently or together. Setting a delay individually or changing discard and failure modes SHALL return the previous value. Discard SHALL suppress receipt while preserving successful sending. Simulated failure SHALL suppress receipt and honor the send completion timing.

#### Scenario: Apply independent delay and outcome controls

- **WHEN** the caller delays one side or both sides of a loop send
- **THEN** each effect SHALL occur inline or later according to its delay
- **AND** changes to individual options SHALL preserve the others
- **AND** discard and simulated failure SHALL produce the configured local results without reflecting the message

### Requirement: UDP activation and publication

The endpoint SHALL bind UDP on a supported family and allocate an available port for port zero. It SHALL attach a compatible bound socket and assume lifetime responsibility on success. A rejected attachment SHALL leave ownership with its caller. The transport SHALL expose its actual bind separately from its publication and support a bounded, configurable number of receives with a default of one.

#### Scenario: Bind, attach and inspect publication

- **WHEN** a caller binds or attaches an eligible UDP socket and optionally specifies a published identity
- **THEN** the transport SHALL report the actual endpoint and the selected published identity separately
- **AND** unavailable binds and incompatible sockets SHALL reject without publishing a transport

### Requirement: Counted SIP datagrams and receive metadata

Each UDP datagram SHALL provide independent SIP input. The transport SHALL withhold incomplete and truncated packets and preserve subsequent datagrams. The receive context SHALL provide the transport, packet byte count, receive time and typed peer. An accepted complete SIP send SHALL write its encoded extent in one datagram to the explicit destination.

#### Scenario: Isolate rejected packets and deliver a complete one

- **GIVEN** a bound transport with an authorized local peer
- **WHEN** an incomplete or truncated datagram is followed by a complete request
- **THEN** only the complete request SHALL reach receive hooks with the actual peer and datagram size
- **AND** an explicit send SHALL produce one datagram containing the complete counted output

### Requirement: Graceful UDP and loop withdrawal

UDP and loop retirement SHALL withdraw new acquisitions and report shutdown. Existing retained handles and accepted operations SHALL preserve graceful use while the endpoint is live. Final release SHALL report destruction and close any owned UDP socket. Endpoint shutdown SHALL force retirement and stop admitted socket work.

#### Scenario: Retain a socket through graceful withdrawal

- **GIVEN** a live endpoint and a retained UDP transport
- **WHEN** the transport is withdrawn and the holder sends, receives and later releases
- **THEN** new acquisition SHALL be refused and the held transport SHALL continue service until release
- **AND** final destruction SHALL release the attached socket and occur after the shutdown observation

### Requirement: UDP transport pause modes

Pausing UDP SHALL suspend SIP admission for the transport. Retention mode SHALL leave the same bound socket available for scoped caller datagram I/O. Closure mode SHALL close the socket. Pausing SHALL wait for already claimed receives and release their socket operation reservations before completing.

#### Scenario: Pause a running transport

- **WHEN** the owner pauses an active UDP transport using either valid mode
- **THEN** a subsequent SIP send SHALL reject without transferring the prepared message
- **AND** only retention mode SHALL allow direct datagram access to the prior socket while paused
- **AND** a claimed receive SHALL finish before pause completes

### Requirement: UDP transport restart choices

A paused UDP transport SHALL permit restart on its retained socket, a fresh bind, or a valid supplied socket. Startup SHALL preserve the transport identity and family. Retained restart SHALL preserve publication when omitted. Replacement SHALL select publication from the new bind or explicit override. A replacement failure SHALL leave the previous paused state and caller ownership intact.

#### Scenario: Resume or replace a paused transport

- **WHEN** the caller restarts on a retained socket or supplies a valid replacement
- **THEN** SIP sending and receiving SHALL resume on the selected socket
- **AND** the actual local bind and published address SHALL describe the selected profile
- **AND** a previous retained socket SHALL close after successful replacement

### Requirement: UDP transition ownership and retirement

Pause and restart SHALL follow the transport's serialized lifecycle. A transition SHALL run outside transport callbacks and SHALL NOT allow a new socket to publish after endpoint closure wins. Restart SHALL wait for a claimed paused socket borrow without holding locks needed by that borrow. Endpoint closure SHALL interrupt active or detached sockets and drain admitted work.

#### Scenario: Restart during direct paused access

- **GIVEN** a direct read on the retained paused socket
- **WHEN** another goroutine starts a permitted restart
- **THEN** the restart SHALL wait for the direct read scope to return
- **AND** no new direct borrow SHALL begin once the restart has claimed the transition

#### Scenario: Retire during a socket transition

- **WHEN** endpoint closure races with a paused borrow or restart
- **THEN** existing owned sockets SHALL be retired and no additional transport admission SHALL succeed
- **AND** a rejected supplied socket SHALL remain with the caller

### Requirement: TCP listener and acquisition

An endpoint SHALL bind TCP on the selected family and expose bind and publication separately. Acquisition SHALL return an owned handle for an eligible pending or connected transport. Ordinary acquisition SHALL reuse by type and observed peer IP and port. Eligible explicit selection SHALL override disabled reuse.

#### Scenario: Acquire and reuse eligible streams

- **GIVEN** a TCP listener registered on an explicit loopback address and assigned port
- **WHEN** a caller acquires for the same peer during establishment and after completion
- **THEN** both acquisitions SHALL identify the same transport and own independent release obligations
- **AND** a distinct acquisition with ordinary reuse disabled SHALL create another outbound transport unless the caller explicitly selects an eligible held connection
- **AND** the accepted connection SHALL be reusable by its observed source address and port

#### Scenario: Bind ownership

- **WHEN** a second exclusive listener attempts the same bind or acquisition has no matching factory or connection
- **THEN** the operation SHALL fail without acquiring a transport
- **AND** endpoint closure SHALL close its registered listeners

### Requirement: TCP framed ingress and segment lifetime

Each connection SHALL automatically receive complete frames in stream order, with exactly one valid Content-Length and configured bounds. A partial frame SHALL remain private until complete. Each delivery SHALL report its own counted extent, observed peer, connection direction and available stream bytes. Each retained frame SHALL preserve the original frame and parsed metadata. Held windows sharing one segment SHALL charge its backing capacity once.

#### Scenario: Receive partial and consecutive frames

- **GIVEN** an inbound or outbound TCP connection
- **WHEN** the peer sends a partial frame, then completes it followed by another frame
- **THEN** only complete frames SHALL be delivered, in wire order and with their distinct extents
- **AND** a retained frame SHALL remain valid when the reader later compacts or replaces its segment

### Requirement: TCP send admission and settlement

Sending over an eligible pending or connected TCP transport SHALL transfer one owned prepared-send handle after validation, hooks and bounded queue admission. Each accepted send SHALL complete once with the nonnegative byte count and a separate error. Whole sends SHALL preserve order and support both connection directions. Failure to establish SHALL disconnect the transport and fail its accepted pending sends.

#### Scenario: Queue a send during connection establishment

- **WHEN** an otherwise valid send is queued while TCP establishment is pending
- **THEN** the send SHALL return pending
- **AND** success SHALL deliver the full counted message to the peer and complete once
- **AND** refusal or cancellation SHALL settle accepted work once without transferring an additional caller reference

### Requirement: TCP withdrawal and idle lifetime

Graceful shutdown SHALL withdraw ordinary reuse and preserve held connected access. Forced shutdown, peer EOF and establishment failure SHALL report disconnection and end socket access. Connected notification SHALL identify direction. Destruction SHALL follow socket closure and final release. Unused accepted connections SHALL expire after configured initial inactivity. Connections without caller holds MAY remain reusable through the general idle deadline.

#### Scenario: Withdraw a held TCP stream

- **GIVEN** a connected TCP transport with an owned handle
- **WHEN** the caller gracefully withdraws it and acquires again for the same peer
- **THEN** normal acquisition SHALL choose a different connection
- **AND** the held transport SHALL still send until disconnected
- **AND** forced shutdown or peer EOF SHALL report disconnection while the held handle remains inspectable
- **AND** releasing the final reference after terminal retirement SHALL report destruction

#### Scenario: Expire unused accepted stream

- **GIVEN** an accepted TCP connection with a configured initial inactivity timeout
- **WHEN** the peer sends no bytes and the application acquires no hold before expiry
- **THEN** the endpoint SHALL close and destroy the connection through automatic progress

### Requirement: TLS listener and outbound acquisition

An endpoint SHALL register a TLS listener and outgoing factory with separate actual and published endpoints. TLS acquisition SHALL return an owned handle that can be pending. Ordinary reuse SHALL match TLS type, observed peer endpoint and compatible immutable client security policy, including server name. Missing compatible factory and eligible connection SHALL fail acquisition.

#### Scenario: Acquire for a locally trusted peer

- **GIVEN** a registered TLS listener and a configured authenticated client policy
- **WHEN** acquisition targets the listener's assigned address and port
- **THEN** the caller SHALL obtain an independently retained transport
- **AND** an eligible same-peer and same-policy acquisition SHALL reuse it
- **AND** a different client identity or verification policy SHALL require an independent connection

### Requirement: TLS local negotiation diagnostics

TLS SHALL expose local attempt and negotiated state separately from SIP transport lifetime. The configured outgoing trust chain and reference identity checks and application veto SHALL apply before local publication. An outgoing verification failure SHALL expose a typed terminal diagnostic and SHALL NOT emit Connected.

#### Scenario: Reject trust or identity failure

- **WHEN** an outgoing connection presents an untrusted or mismatched server identity
- **THEN** local negotiation SHALL fail and publish the classification of that failure
- **AND** no locally rejected transport SHALL transmit SIP

#### Scenario: Report missing required client certificate

- **WHEN** the TLS listener requires an authenticated client certificate and the peer supplies none
- **THEN** failed acceptance SHALL expose the local and peer addresses and a cause
- **AND** the listener SHALL emit neither Connected nor SIP ingress for that socket

### Requirement: SIP framing over authenticated TLS

An established TLS stream SHALL deliver SIP plaintext with complete counted Content-Length framing and independent receive metadata. It SHALL preserve owned frames and withhold a partial message when input ends. Leading CRLF pairs SHALL be skipped and consecutive frames SHALL be delivered once in order.

#### Scenario: Receive a complete frame and a partial suffix

- **WHEN** a locally authenticated TLS stream contains a complete SIP frame followed by a partial frame
- **THEN** the endpoint SHALL deliver the complete frame with its actual source endpoint and exact counted length
- **AND** the partial suffix SHALL remain private until complete or be discarded at terminal EOF

### Requirement: TLS send timing and shutdown

An accepted pending TLS send SHALL settle once after local success or failure. An established idle TLS stream SHALL support a counted inline result without a completion callback. Queued frames SHALL remain local until verification permits delivery. Forced close SHALL report disconnection before returning and final destruction SHALL follow final reference release.

#### Scenario: Send before and after authentication

- **WHEN** SIP is queued during negotiation
- **THEN** a verified successful stream SHALL write the message once and deliver its counted result
- **AND** failure SHALL complete the queued send once with its error and no SIP bytes sent
- **AND** a later write admitted inline on an idle established stream SHALL return its result without invoking its completion

#### Scenario: Force shutdown while held

- **WHEN** a caller forces an established TLS transport to shut down while retaining a reference
- **THEN** disconnection SHALL be reported synchronously
- **AND** the retained transport SHALL remain valid for state inspection until final release

### Requirement: Transport package policy

The Go transport package SHALL own TLS policy, datagram socket preparation and incremental stream frame extent. The endpoint SHALL use these operations while retaining the admitted socket, send and frame lifetimes.

#### Scenario: Preserve transport behavior across the package boundary

- **WHEN** endpoint code starts a socket, negotiates TLS, replaces a paused UDP socket or consumes fragmented stream headers
- **THEN** the transport package SHALL supply the existing policy and frame extent and the endpoint SHALL preserve ownership on success and failure

### Requirement: Transport package listeners

TCP and TLS listener handles SHALL belong to the Go transport package.
Listener closure SHALL withdraw the endpoint factory and join native
accept work while already established connections retain their independent
lifetime.

#### Scenario: Close an endpoint-created listener

- **WHEN** a caller closes a live transport listener
- **THEN** the underlying listener and acceptance work SHALL retire and an established connection SHALL remain usable according to its own lifetime

### Requirement: Transport package owns native ingress state

The Go transport implementation SHALL own UDP binding generations and
stream frame reads. Endpoint admission SHALL preserve the shared socket,
frame and callback lifetimes across the package boundary.

#### Scenario: Preserve socket identity on restart

- **WHEN** a caller restarts a retained UDP socket or replaces it with a different socket
- **THEN** the transport binding SHALL preserve the generation on reuse and advance it on replacement

#### Scenario: Read a fragmented stream with a retained frame

- **WHEN** a stream must grow its reader buffer while an older frame is retained
- **THEN** growth SHALL respect the endpoint budget and leave the retained frame intact
