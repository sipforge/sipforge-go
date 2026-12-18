# sip-transports Specification

## Purpose

Define the externally observable SIP transport profiles, delivered messages and peer endpoints, send outcomes, and transport lifecycle.

## Requirements

### Requirement: Network transport type metadata

The transport type query SHALL expose the protocol name, address family, transport properties, and default SIP port for each supported UDP, TCP, and TLS type.

#### Scenario: IPv4 and IPv6 variants

- **GIVEN** an IPv6-enabled profile
- **WHEN** the caller queries the IPv4 and IPv6 variants of UDP, TCP, and TLS
- **THEN** each variant SHALL report its corresponding address family
- **AND** the protocol names SHALL be UDP, TCP, and TLS for both families
- **AND** the property flags SHALL indicate datagram for UDP, reliable for TCP, and reliable and secure for TLS
- **AND** the default SIP ports SHALL be 5060 for UDP and TCP and 5061 for TLS

### Requirement: Transport lookup by protocol name

Name lookup SHALL recognize the registered network protocol names regardless of ASCII letter case.

#### Scenario: Case variants

- **WHEN** the caller looks up uppercase, lowercase, and mixed case spellings of UDP, TCP, or TLS
- **THEN** the spellings for each protocol SHALL resolve to the same type

#### Scenario: Unrecognized names

- **WHEN** the caller looks up UDP6, TCP6, TLS6, or an unknown protocol name
- **THEN** the result SHALL be the unspecified type

### Requirement: Local transport type distinction

Type metadata SHALL distinguish loop from loop-datagram.

#### Scenario: Local type metadata

- **WHEN** the caller queries the two local transport types
- **THEN** loop and loop-datagram SHALL have distinct type metadata

### Requirement: SIP datagram isolation

UDP reception SHALL use each datagram as an independent input for one SIP message. The SIP message envelope contract governs datagram body extent under RFC 3261 sections 7.5 and 18.3.

#### Scenario: An incomplete datagram followed by a valid message

- **WHEN** a datagram ends before its declared body length and a separate datagram contains a complete valid message
- **THEN** the transport SHALL withhold delivery of the incomplete message
- **AND** it SHALL process the subsequent datagram independently

### Requirement: SIP stream boundaries

TCP and TLS reception SHALL delimit SIP messages using the SIP message envelope contract and RFC 3261 sections 7.5, 18.3, and 20.14. A complete stream message SHALL have a Content-Length field, including compact form, that specifies the exact number of body octets.

#### Scenario: Incomplete suffix

- **WHEN** stream input contains a complete SIP message followed by an incomplete message
- **THEN** the transport SHALL deliver the complete message
- **AND** it SHALL retain the incomplete suffix for subsequent stream input

#### Scenario: Multiple complete messages

- **WHEN** stream input contains consecutive complete SIP messages
- **THEN** the transport SHALL deliver each message once in stream order

#### Scenario: Leading CRLF

- **WHEN** one or more complete CRLF pairs precede a SIP start line
- **THEN** message delivery SHALL ignore those pairs

#### Scenario: Peer closes mid-message

- **WHEN** the stream ends before all octets of a message arrive
- **THEN** the transport SHALL withhold delivery of that incomplete message

### Requirement: Explicit transport send outcomes

An explicit send SHALL take a live selected transport, prepared transmit message, concrete destination with its address length, and optional caller token and completion callback. It SHALL distinguish immediate success, immediate failure, and pending completion. A success count reports local submission for the associated message.

#### Scenario: Immediate success with a count output

- **WHEN** the send variant with a byte-count output succeeds immediately
- **THEN** it SHALL return success and write the sent byte count
- **AND** the supplied completion callback SHALL remain uncalled

#### Scenario: Immediate failure

- **WHEN** submission fails immediately
- **THEN** it SHALL return an error and leave the immediate count output unchanged
- **AND** the supplied completion callback SHALL remain uncalled

#### Scenario: Pending send

- **WHEN** submission returns pending
- **THEN** the immediate count output SHALL remain unchanged
- **AND** the supplied completion callback SHALL receive the original token and transmit data with the positive sent byte count on success or a negative status on failure

### Requirement: UDP activation

UDP startup SHALL register a transport for a supported IPv4 or IPv6 bind address. It SHALL allocate an available port for port zero and report a bind failure when the requested address and port cannot be acquired.

#### Scenario: Explicit loopback bind with an allocated port

- **WHEN** the caller starts UDP on an explicit IPv4 or IPv6 loopback address with port zero
- **THEN** startup SHALL return an active transport reporting the requested address and an assigned nonzero port

#### Scenario: Unavailable bind

- **GIVEN** a local UDP endpoint occupied exclusively
- **WHEN** the caller requests a second UDP bind to that endpoint without address reuse
- **THEN** startup SHALL report a bind failure

### Requirement: UDP attachment

A SIP endpoint SHALL accept an existing family-matched, bound UDP socket and enable SIP delivery through it. Successful attachment SHALL transfer responsibility for the socket lifetime to the transport.

#### Scenario: Deliver through an attached socket

- **WHEN** the caller attaches a bound UDP socket and an owned peer sends a valid SIP datagram to its bound endpoint
- **THEN** event processing SHALL deliver the message on the attached transport
- **AND** final destruction of the transport SHALL close the attached socket

### Requirement: UDP published identity

UDP SHALL expose its actual local bind endpoint separately from its published host and port. With an explicit local bind address and no configured publication, the published identity SHALL use that address and its assigned port.

#### Scenario: Explicit publication differs from the bind

- **GIVEN** an active UDP transport bound to a specific local IP address, with an explicitly configured published host and port that differ from its bind endpoint
- **WHEN** the caller inspects the endpoints and sends a datagram to an owned peer
- **THEN** the exposed publication SHALL equal the configured publication
- **AND** the exposed bind and the datagram source endpoint SHALL equal the actual bound endpoint

#### Scenario: Implicit publication on a specific bind

- **WHEN** the caller starts UDP on a specific local bind address and requests port zero without a publication
- **THEN** the published host and port SHALL equal the bound address and assigned port

### Requirement: UDP receive operation count

UDP configuration SHALL accept a receive operation count for concurrent outstanding receive operations, and the initialized count SHALL be one.

#### Scenario: Inspect defaults and override the receive count

- **WHEN** the caller inspects the initialized UDP configuration and subsequently starts a transport with a supported larger count
- **THEN** the initialized count SHALL be one
- **AND** startup SHALL accept the configured count

### Requirement: SIP UDP transmission

An active UDP transport SHALL submit a prepared SIP message as one datagram to the caller's concrete destination in the transport's address family.

#### Scenario: Send to a supplied peer

- **GIVEN** an active UDP transport and an owned UDP peer of the same family
- **WHEN** the caller sends a prepared valid SIP message to the peer's address and port
- **THEN** the peer SHALL be able to receive one datagram containing the complete encoded message

### Requirement: SIP UDP receive metadata

Delivery of a well-formed SIP datagram SHALL identify the receiving transport and expose packet length, receive timestamp, source socket address and address length, numeric source address text, and source port. The packet bytes and receive descriptor SHALL be borrowed for the processing lifetime. A receiver that needs data afterward MUST copy it or obtain an independently owned receive descriptor.

#### Scenario: Receive one valid SIP request

- **WHEN** an owned peer sends one complete SIP request to the bound UDP endpoint and the endpoint processes the datagram
- **THEN** the receiver SHALL observe one delivered request with the receiving transport, datagram byte count, and receive timestamp
- **AND** the source socket address, its length, and the source port SHALL describe the actual peer endpoint

### Requirement: UDP pause with socket retention

In the verified sequential IPv4 profile, pausing UDP with socket retention SHALL suspend SIP sending and receiving while leaving the same bound socket accessible for caller datagram I/O.

#### Scenario: Send through a paused SIP transport

- **WHEN** the caller pauses UDP in retention mode and submits a SIP send on that transport
- **THEN** the send SHALL return an immediate transport-unavailable status
- **AND** the caller SHALL still be able to perform datagram I/O directly on the retained socket

### Requirement: UDP restart on the retained socket

In the verified sequential IPv4 profile, restarting a paused UDP transport in retention mode SHALL resume SIP delivery on the same socket. It SHALL preserve the existing published host and port when the caller omits a new publication.

#### Scenario: Resume with no publication override

- **GIVEN** a UDP transport paused in retention mode with a published endpoint
- **WHEN** the caller restarts it in retention mode without a new publication
- **THEN** SIP sending and receiving SHALL resume on the retained socket
- **AND** the published endpoint SHALL remain the same

### Requirement: UDP pause with socket closure

In the verified sequential IPv4 profile, pausing UDP in socket closure mode SHALL suspend SIP sending and receiving and close its bound socket.

#### Scenario: Query the closed socket

- **WHEN** the caller pauses an active UDP transport using socket closure
- **THEN** querying the transport socket SHALL return an invalid handle

### Requirement: UDP restart with socket replacement

In the verified sequential IPv4 profile, replacement-mode restart SHALL accept either a bind address for a new socket or a caller-supplied bound socket. On success it SHALL close any previous transport socket and resume SIP sending and receiving through the replacement.

#### Scenario: Replace with a newly bound socket

- **WHEN** the caller restarts a paused UDP transport in replacement mode using a specific bind address, port zero, and no new publication
- **THEN** the replacement socket SHALL bind at the specified address and an assigned port
- **AND** the transport publication SHALL report that address and port

#### Scenario: Replace with a caller-supplied socket

- **WHEN** the caller restarts a paused UDP transport in replacement mode using a family-matched bound socket and explicit publication
- **THEN** the transport SHALL use that socket and explicit publication
- **AND** final destruction SHALL close the replacement socket

### Requirement: UDP pause and restart calling conditions

Callers MUST serialize pause and restart for a given UDP transport. Socket retention and socket closure are mutually exclusive pause modes. Socket retention and replacement are mutually exclusive restart modes. Both operations MUST be called outside that transport's callbacks and without locks required by the receive path.

#### Scenario: Restart during a permitted receive overlap

- **GIVEN** a read already in progress and a caller complying with the restart calling conditions
- **WHEN** UDP restart begins
- **THEN** restart SHALL wait for the active read to finish before completing

### Requirement: UDP and loop graceful shutdown

Graceful shutdown of UDP or loop SHALL produce a shutdown event and withdraw the transport from new acquisitions. Existing reference holders SHALL retain access during graceful shutdown.

#### Scenario: Continue using a held UDP transport after shutdown

- **GIVEN** a caller holding a reference to an active UDP transport
- **WHEN** the caller initiates graceful shutdown and sends and receives valid messages through the held transport
- **THEN** shutdown SHALL be reported
- **AND** SIP delivery through the held transport SHALL continue

### Requirement: UDP and loop reference lifetime

A held UDP or loop reference SHALL prevent final destruction. After explicit shutdown and final release, subsequent event processing SHALL allow destruction and report a destroy event. UDP destruction SHALL release its bound socket.

#### Scenario: Hold through event processing and then release

- **GIVEN** a shut down UDP or loop transport with a held reference
- **WHEN** the caller polls while holding the reference, releases it, and continues polling through destruction
- **THEN** destruction SHALL be deferred until after release
- **AND** the transport SHALL report destruction
- **AND** for UDP, the transport's bound socket SHALL be closed

### Requirement: Local loop startup reference

Starting a datagram loop SHALL return a transport without a caller reference. The caller SHALL be able to retain a reference to use it across event processing.

#### Scenario: Retain a started loop transport

- **WHEN** the caller starts a datagram loop, retains a reference, initiates shutdown, and later releases that reference
- **THEN** event processing after that release SHALL be able to destroy the transport with no further reference owed for startup

### Requirement: Local loop reflection

A started datagram loop transport with discard and simulated failure disabled SHALL reflect a successful outgoing SIP message as incoming on the same transport and endpoint with a synthetic receive identity. With no delays, reflection SHALL deliver the incoming message before the send returns.

#### Scenario: Default zero-delay reflection

- **WHEN** the caller sends a valid SIP request through a newly started datagram loop with default settings
- **THEN** the send SHALL succeed immediately and provide the sent byte count when requested
- **AND** the receive path SHALL deliver the reflected request on that same transport before the send call returns
- **AND** the supplied send completion callback SHALL remain uncalled

### Requirement: Local loop delay controls

Datagram loop SHALL support independently configurable receive and send-completion delays in milliseconds. The individual setters SHALL return previous values when requested, and a joint setter SHALL set both delays. The successful-send scenarios apply with discard and simulated failure disabled.

#### Scenario: Delay only the receive

- **GIVEN** a nonzero receive delay and zero send-completion delay
- **WHEN** the caller sends a valid SIP message
- **THEN** the send SHALL succeed immediately
- **AND** receipt SHALL be deferred to later event processing

#### Scenario: Delay only send completion

- **GIVEN** zero receive delay and a nonzero send-completion delay
- **WHEN** the caller sends a valid SIP message with a completion callback
- **THEN** the receive SHALL be immediate
- **AND** the send SHALL return pending
- **AND** later event processing SHALL deliver the completion with the original token and sent byte count

#### Scenario: Defer both events

- **GIVEN** a nonzero delay set for both receive and send completion
- **WHEN** the caller sends a valid SIP message with a completion callback
- **THEN** the send SHALL return pending and both events SHALL be deferred to later event processing

#### Scenario: Change one delay and inspect the previous value

- **GIVEN** receive and send-completion delays have been set to known values
- **WHEN** the caller changes one delay through its individual setter and requests its previous value
- **THEN** the setter SHALL report the previous value for that delay
- **AND** the other delay SHALL remain at its configured value

### Requirement: Local loop discard mode

With only discard enabled and both delays zero, datagram loop SHALL report a successful immediate send without delivering an incoming message.

#### Scenario: Drop a successfully submitted message

- **GIVEN** simulated failure is disabled and both delays are zero
- **WHEN** the caller enables discard and sends a valid SIP request
- **THEN** the send SHALL succeed immediately and no receive event SHALL occur for that request

### Requirement: Local loop mode setting results

When changing the datagram loop discard or simulated failure flag, the caller SHALL be able to obtain the previous value of that flag.

#### Scenario: Obtain the prior mode

- **GIVEN** either flag is disabled
- **WHEN** the caller enables it, then disables it, and requests the previous value for each change
- **THEN** the first change SHALL report disabled and the second change SHALL report enabled

### Requirement: Local loop simulated send failure

With only simulated failure enabled, a datagram loop send SHALL fail without reflecting the message when both delays are zero or both are nonzero.

#### Scenario: Immediate simulated failure

- **GIVEN** both delays are zero and only simulated failure is enabled
- **WHEN** the caller sends a valid SIP message with a completion callback
- **THEN** the send SHALL return an immediate error
- **AND** neither the send callback nor a receive event SHALL occur

#### Scenario: Deferred simulated failure

- **GIVEN** both delays are nonzero and only simulated failure is enabled
- **WHEN** the caller sends a valid SIP message with a completion callback
- **THEN** the send SHALL return pending
- **AND** later event processing SHALL invoke the callback with a negative status without delivering the message

### Requirement: TCP listener registration

Starting TCP on a supported address family SHALL register a listener and make that profile available for outbound acquisition. The listener SHALL expose the bound endpoint and any explicitly configured published host and port separately.

#### Scenario: Start on an explicit loopback address

- **WHEN** the caller starts TCP on an IPv4 or enabled IPv6 loopback address with port zero and a distinct published host and port
- **THEN** the listener SHALL expose the supplied local address and an assigned nonzero port
- **AND** it SHALL expose the configured publication separately

#### Scenario: Unavailable bind

- **GIVEN** a TCP endpoint with an exclusive listener
- **WHEN** the caller starts another listener at the same endpoint without address reuse
- **THEN** startup SHALL return an error

#### Scenario: Missing outbound factory

- **WHEN** the caller requests TCP acquisition with neither a registered TCP factory nor an eligible connection for the peer
- **THEN** acquisition SHALL return an error

#### Scenario: Endpoint destruction

- **WHEN** the SIP endpoint is destroyed
- **THEN** its registered TCP listener SHALL close

### Requirement: TCP acquisition and establishment

TCP transport acquisition SHALL allow a caller to obtain an outbound transport while connection establishment is pending. The connected event SHALL report successful establishment and connection direction independently of the acquisition result.

#### Scenario: Establish a connection to a listener

- **GIVEN** a TCP listener on an explicit loopback endpoint
- **WHEN** an outbound transport is acquired for that endpoint and the SIP endpoint is polled
- **THEN** the acquisition SHALL return the outbound transport
- **AND** successful establishment SHALL report a connected event for the outbound transport

#### Scenario: Accept an inbound connection

- **WHEN** a peer connects to a SIP TCP listener and the endpoint polls through the accept
- **THEN** a connected event SHALL identify the accepted transport as inbound

### Requirement: TCP reuse by peer endpoint

With reuse enabled and no overriding selection, TCP acquisition SHALL reuse an eligible pending or connected transport matching the requested type, peer IP address and peer port when such a transport is available. For an accepted connection the matching peer endpoint SHALL be its observed source IP address and source port under RFC 3261 section 18. RFC 5923 section 2 defines Via alias reuse separately.

#### Scenario: Repeat an outbound acquisition

- **WHEN** the caller acquires TCP for the same peer during a pending outbound connection and again after that connection is established
- **THEN** both acquisitions SHALL return the same eligible transport

#### Scenario: Acquire for an accepted peer

- **GIVEN** an eligible accepted TCP connection
- **WHEN** the caller acquires TCP for the accepted peer's source IP address and source port
- **THEN** acquisition SHALL return that accepted transport

### Requirement: TCP acquisition selector precedence

When normal reuse is disabled, acquisition SHALL initiate a distinct outbound TCP connection if a suitable registered factory is available. An explicitly selected eligible transport SHALL take precedence over disabling normal reuse.

#### Scenario: Disable ordinary reuse

- **GIVEN** a registered TCP factory and an eligible open transport for the requested peer
- **WHEN** the caller acquires with reuse disabled and no explicit selection of a connection
- **THEN** acquisition SHALL return a distinct outbound transport

#### Scenario: Select a held connection while normal reuse is disabled

- **GIVEN** an eligible held TCP connection for the requested peer
- **WHEN** the caller explicitly selects that connection and disables ordinary reuse
- **THEN** acquisition SHALL return the selected transport

### Requirement: TCP receive metadata

TCP delivery SHALL identify the connection, its direction, the peer IP address and port, and the complete framed SIP message. The framed message length counts only that message. The receive-buffer count MAY cover more than one framed message.

#### Scenario: Receive on an accepted or outbound connection

- **GIVEN** a connected stream that was accepted or acquired outbound
- **WHEN** its peer sends a valid SIP message and the SIP endpoint processes it
- **THEN** delivery SHALL report the connection and the corresponding incoming or outgoing direction
- **AND** the reported source SHALL equal the peer endpoint
- **AND** the framed message length SHALL equal the delivered message's wire extent

#### Scenario: Report separate lengths for consecutive messages

- **GIVEN** two complete encoded SIP messages of different known lengths made available in one stream fragment
- **WHEN** endpoint polling delivers the two messages in order
- **THEN** each delivery SHALL report its own message length even if the receive-buffer count covers both

### Requirement: TCP bidirectional delivery

An established TCP connection SHALL support sending and receiving SIP messages regardless of whether the transport was accepted or acquired outbound.

#### Scenario: Server sends on the accepted stream

- **GIVEN** an established connection between a SIP TCP listener and an outbound SIP TCP transport
- **WHEN** the listener side sends a valid SIP message over its accepted connection and the endpoints are polled
- **THEN** the outbound transport SHALL deliver the received message

### Requirement: TCP sends pending during establishment

An otherwise valid send queued during TCP establishment SHALL complete after the connection becomes available or report failure if establishment fails.

#### Scenario: Send while connecting

- **GIVEN** a TCP transport with establishment pending
- **WHEN** the caller submits a valid message with a completion callback and then polls through successful establishment and transmission
- **THEN** the send SHALL return pending
- **AND** the callback SHALL run once with the sent byte count
- **AND** the peer SHALL be able to read the complete SIP message from the established stream

### Requirement: TCP connection failure with a pending send

When an acquired TCP transport fails to establish a connection, polling SHALL report disconnection with a failure status and complete a pending send with failure.

#### Scenario: Connection refused after acquisition

- **GIVEN** a pending TCP transport targeting an owned loopback endpoint that refuses connections
- **WHEN** the caller submits a send with a completion callback before the connection failure is reported and then polls through that failure
- **THEN** the send SHALL return pending
- **AND** the transport SHALL report disconnection with a failure status while the caller still retains it
- **AND** the callback SHALL run once with a negative result
- **AND** final reference release SHALL produce no duplicate send completion

### Requirement: TCP endpoint event processing

Endpoint polling SHALL service TCP connection events, incoming messages, queued send completions, and transport timers.

#### Scenario: Poll after receiving a partial stream frame

- **GIVEN** an established TCP connection and only a prefix of a valid SIP message available
- **WHEN** the application polls, then supplies the remaining bytes and polls again
- **THEN** the message SHALL be withheld until the frame is complete
- **AND** polling after frame completion SHALL deliver the message

### Requirement: TCP graceful shutdown

Graceful TCP shutdown SHALL report a shutdown event and withdraw the connection from normal acquisitions. Existing reference holders SHALL retain use of the connection while it remains connected.

#### Scenario: Graceful shutdown with a held reference

- **GIVEN** an established TCP transport with a held reference and an available factory
- **WHEN** the caller invokes graceful shutdown and performs normal acquisition for that peer
- **THEN** the shutdown event SHALL be reported
- **AND** the new acquisition SHALL return a different transport
- **AND** the held transport SHALL still permit sends while connected

### Requirement: TCP forced shutdown

Forced TCP shutdown SHALL immediately report disconnection to existing users. Final destruction SHALL wait until all references are released.

#### Scenario: Force shutdown before releasing the held transport

- **WHEN** the caller forces shutdown of an established TCP connection while holding a reference
- **THEN** disconnection SHALL be reported during the operation
- **AND** the transport SHALL remain allocated until the held reference is released

### Requirement: TCP peer EOF lifecycle

Peer EOF on a held TCP connection SHALL report disconnection and shutdown. An outstanding reference SHALL defer final destruction until its release and subsequent event processing.

#### Scenario: Peer EOF while the transport is held

- **WHEN** the peer closes an established TCP connection and the endpoint polls while the caller holds a reference
- **THEN** the endpoint SHALL report disconnection and shutdown
- **AND** the endpoint SHALL report destruction after final release and subsequent event processing

### Requirement: TCP reference lifetime

Each successful TCP acquisition SHALL supply a reference that the caller MUST release after use. An active transport without a reference MAY remain available for reuse until idle expiry. Final destruction after explicit shutdown SHALL follow final reference release.

#### Scenario: Reacquire an active connection before idle expiry

- **GIVEN** an eligible live connection with reuse enabled
- **WHEN** the caller releases its last reference and then reacquires for the same peer before the transport is retired for idleness
- **THEN** acquisition SHALL return the same transport with a new reference

#### Scenario: Release after explicit shutdown

- **GIVEN** a caller retaining a TCP transport after explicit graceful or forced shutdown
- **WHEN** the caller releases the final reference and the endpoint processes pending events
- **THEN** the transport SHALL be destroyed and report a destruction event

### Requirement: TCP initial inbound inactivity timeout

TCP SHALL support a configured initial inactivity timeout for accepted connections. An accepted connection with no incoming data and no acquired reference SHALL be destroyed when that timeout expires and the endpoint processes its timers.

#### Scenario: Idle accepted connection

- **GIVEN** a TCP listener configured with a finite initial inactivity timeout
- **WHEN** a peer connects and sends no bytes, no caller acquires the connection, and polling processes timeout expiry
- **THEN** the transport SHALL destroy the unused accepted connection

### Requirement: TLS listener registration

TLS startup SHALL register a listener and make its factory available for outbound acquisition in the chosen supported address family. With an explicit loopback bind and no configured publication, the published endpoint SHALL use that bind address and its assigned port.

#### Scenario: Explicit loopback bind with port zero

- **WHEN** the caller starts TLS on an IPv4 or enabled IPv6 loopback address with port zero and no configured publication
- **THEN** the listener SHALL bind to the specified address and an assigned nonzero port
- **AND** the factory SHALL publish the bound address and assigned port

#### Scenario: Separate publication

- **WHEN** the caller starts TLS with a distinct published address and port
- **THEN** the factory SHALL publish that address and port independently of its bound endpoint

### Requirement: TLS acquisition and establishment

TLS acquisition SHALL allow a caller to obtain a referenced outbound transport while negotiation is pending. Acquisition SHALL fail when neither a compatible registered factory nor a suitable transport exists. Successful local negotiation satisfying the local verification policy SHALL report a connected event. The verified event sequences use TLS 1.2 and one polling thread per endpoint.

#### Scenario: Establish a trusted connection

- **GIVEN** a TLS listener on an explicit IPv4 or enabled IPv6 loopback endpoint and a client configured for strict verification of that listener
- **WHEN** the caller acquires TLS for that endpoint and both sides poll through successful negotiation
- **THEN** the acquisition SHALL return the outbound transport
- **AND** the peers SHALL each report their connected event on local success

#### Scenario: Acquire without a factory or suitable transport

- **WHEN** the caller requests a TLS transport from an endpoint with neither a compatible registered factory nor a suitable transport
- **THEN** acquisition SHALL return an error

### Requirement: TLS connected state information

A TLS connected event SHALL expose the established secure socket state, the local and peer endpoints, and the peer verification result during the state callback.

#### Scenario: Inspect connected events on both peers

- **GIVEN** a TLS client and listener with compatible credentials and verification policy
- **WHEN** the endpoints poll through successful negotiation and invoke their connected callbacks
- **THEN** each callback SHALL expose an established secure socket, its endpoints, and its local peer verification result

### Requirement: TLS send completion

A valid SIP send submitted while TLS negotiation is pending SHALL remain pending until local negotiation succeeds and local verification permits delivery, or establishment fails. Once usable under local policy, TLS SHALL support immediate successful sends under the explicit transport send contract.

#### Scenario: Send queued before successful negotiation

- **GIVEN** a pending TLS connection and a peer with compatible credentials and settings
- **WHEN** the caller submits a valid SIP message with a completion callback and then polls through successful negotiation and transmission
- **THEN** the send SHALL return pending
- **AND** the callback SHALL run once with the sent byte count
- **AND** the peer SHALL be able to receive the SIP message after negotiation

#### Scenario: Send immediately after negotiation

- **GIVEN** an established usable TLS connection able to complete a small send immediately
- **WHEN** the caller submits that message with a sent-byte output and completion callback
- **THEN** submission SHALL return success and report its byte count
- **AND** the supplied completion callback SHALL remain uncalled

### Requirement: TLS reuse for the same peer and name

With normal reuse enabled, TLS acquisition SHALL reuse an eligible established transport for the matching TLS type, peer IP address and port, and server name.

#### Scenario: Reacquire for the same endpoint and name

- **GIVEN** an eligible established TLS transport
- **WHEN** the caller acquires with the same TLS type, peer endpoint, and server name
- **THEN** acquisition SHALL return the existing transport with a reference

### Requirement: TLS receive metadata

SIP delivery on an accepted TLS connection SHALL identify that transport and the actual peer source IP address and port.

#### Scenario: Exchange two SIP requests through one TLS connection

- **GIVEN** an established TLS connection and two prepared SIP requests with distinguishable message fields or bodies
- **WHEN** the caller sends both through the same transport and the receiving endpoint processes them
- **THEN** both requests SHALL be delivered in order on the same accepted TLS transport
- **AND** the delivered requests SHALL retain their SIP methods, Call-IDs, CSeq values and bodies
- **AND** each source endpoint SHALL identify the actual peer

### Requirement: TLS server verification outcomes

TLS SHALL expose local server certificate verification outcomes separately from SIP transport state. Strict enforcement of a trust or identity failure SHALL produce a local disconnected outcome without a connected event on the rejecting client. Reporting-only mode can establish an otherwise compatible connection and report the trust failure. A secure socket establishment diagnostic MAY coexist with SIP transport verification failure.

#### Scenario: Report an unrelated trust anchor with enforcement disabled

- **GIVEN** a local TLS server with a certificate unrelated to the client's trust anchor and otherwise compatible configuration
- **WHEN** the client connects with strict verification disabled
- **THEN** the client SHALL report connected and expose the trust failure in its verification flags
- **AND** the connection SHALL be usable for SIP delivery

#### Scenario: Reject an untrusted certificate under strict verification

- **GIVEN** the same unrelated trust anchor and compatible configuration
- **WHEN** the client connects with strict verification enabled
- **THEN** the client SHALL report disconnection with a verification failure and expose the trust failure flag

#### Scenario: Reject a mismatching name under strict verification

- **GIVEN** a trusted server certificate whose identifiers differ from the client's configured reference name
- **WHEN** the client connects with strict verification enabled
- **THEN** the client SHALL report disconnection with a verification failure and expose the identity mismatch flag

### Requirement: TLS establishment failure with a pending send

When local TLS negotiation fails or local verification rejects the connection, the transport SHALL complete a pending SIP send once with a negative status and SHALL withhold that SIP message from the peer.

#### Scenario: Strict client rejects the server certificate

- **GIVEN** a valid SIP message queued while the client is negotiating with a server whose certificate the client rejects
- **WHEN** endpoint polling surfaces the local client verification failure
- **THEN** the client's pending send callback SHALL run once with a negative result
- **AND** the server SHALL receive no SIP message from that send
- **AND** the client's failure SHALL be reported independently of any connected event reported by the server

### Requirement: TLS required client certificate

A TLS 1.2 listener configured to require a client certificate SHALL report a failed accept with the local and peer endpoints and an error when the client presents no certificate.

#### Scenario: Required certificate is missing

- **GIVEN** a TLS 1.2 listener requiring client certificates and a client configured without credentials
- **WHEN** the client connects and queues a SIP send before the endpoints poll through negotiation
- **THEN** the failed-accept callback SHALL report the server and client endpoints and an error
- **AND** the server SHALL produce neither a connected event nor a SIP message delivery for that connection
- **AND** the client SHALL report disconnection and a failed send completion

### Requirement: TLS forced shutdown and reference lifetime

Forced shutdown of an accepted TLS connection SHALL immediately report local disconnection and defer destruction while a caller holds a reference.

#### Scenario: Force shutdown of an established TLS transport

- **GIVEN** an accepted TLS transport and a corresponding outbound transport, each held by a caller
- **WHEN** the accepting caller forces shutdown, both endpoints process events, and the accepting caller releases its reference and continues polling
- **THEN** the accepted transport SHALL report immediate local disconnection
- **AND** the outbound transport SHALL report disconnection through event processing while it is still held
- **AND** the accepting endpoint SHALL report destruction after release of its final reference and further polling
