# network-io Specification

## Purpose

Define observable IPv4 socket and poll-driven I/O behavior with an initialized runtime, valid live objects, and controlled I/O readiness. The verified queue profiles are macOS arm64 with select in Debug or Release and kqueue in Release, subject to the backend and transport named in each requirement.

## Requirements

### Requirement: IPv4 socket creation

The library SHALL provide an IPv4 datagram socket or, with TCP support enabled, an IPv4 stream socket on successful creation. A zero protocol selector SHALL select the default protocol for the requested family and type. Creation failure SHALL return an invalid handle.

#### Scenario: Default IPv4 protocols

- **WHEN** an IPv4 datagram socket and an IPv4 stream socket are successfully created with protocol zero in a TCP-enabled build
- **THEN** the returned live handles SHALL support UDP and TCP respectively

#### Scenario: TCP disabled

- **WHEN** an IPv4 TCP socket is requested in a build with TCP disabled
- **THEN** creation SHALL fail and return an invalid handle

### Requirement: Local socket binding

The library SHALL bind an IPv4 socket to an available requested local endpoint. A successful bind with port zero SHALL choose a nonzero port, which the local endpoint query SHALL report.

#### Scenario: Ephemeral loopback port

- **WHEN** an IPv4 socket is bound to the explicit loopback address with port zero and its local endpoint is queried
- **THEN** the query SHALL return that address and the selected nonzero port

#### Scenario: Occupied endpoint

- **GIVEN** a UDP socket bound to an explicit IPv4 loopback endpoint with address reuse disabled
- **WHEN** a second UDP socket attempts a conflicting bind with address reuse disabled
- **THEN** the second bind SHALL fail

### Requirement: Socket close

A successful close SHALL end the caller's ownership of the socket handle.

#### Scenario: Reusing a released local endpoint

- **GIVEN** a UDP socket has exclusive use of an IPv4 loopback endpoint
- **WHEN** the caller successfully closes that socket and binds a fresh UDP socket to the now available endpoint
- **THEN** the fresh bind SHALL succeed

### Requirement: Datagram transfer

A successful UDP send SHALL submit one datagram locally and report its byte count. A successful receive with sufficient capacity SHALL return one datagram's payload and byte count and report the requested sender endpoint and actual address size. UDP offers no delivery, ordering, or duplicate protection guarantees. [RFC 768, Introduction](https://www.rfc-editor.org/rfc/rfc768.html)

#### Scenario: Receive with optional sender metadata

- **GIVEN** two bound IPv4 UDP sockets and a receive buffer that can hold either of two distinct datagrams
- **WHEN** one socket successfully sends both datagrams to the other in separate calls and the receiver reads each after it becomes available, requesting source metadata only for the first receive
- **THEN** each send SHALL report its payload size
- **AND** each receive SHALL return one complete datagram and its byte count
- **AND** the first receive SHALL report the sending socket's address and port and the actual address size when that size is requested

#### Scenario: Empty UDP payload

- **WHEN** a UDP socket successfully sends an empty datagram and the destination reads that datagram with positive capacity
- **THEN** both operations SHALL report success with zero bytes

### Requirement: Datagram truncation

An ordinary UDP receive with insufficient capacity SHALL consume the datagram without retaining the excess for subsequent reads. In the verified macOS socket profile, the receive SHALL succeed and report the prefix copied within capacity.

#### Scenario: Truncated UDP payload

- **GIVEN** an IPv4 UDP socket on macOS with a single four-byte datagram ready
- **WHEN** the caller receives into a two-byte buffer and then immediately tries another receive in nonblocking mode
- **THEN** the first receive SHALL succeed and return the first two bytes and count two
- **AND** the second receive SHALL report would-block

### Requirement: Stream listener and accepted connection

A bound TCP socket SHALL support listening for incoming connections. After successful TCP connect and accept, both connected sockets SHALL support local and peer endpoint queries. Accept SHALL return a distinct socket and the peer endpoint when requested. The listener SHALL remain available for other connections, and an accepted socket SHALL remain usable after the listener closes.

#### Scenario: Separate connected handles

- **GIVEN** a bound IPv4 TCP socket and two IPv4 TCP client sockets
- **WHEN** the caller listens on the bound socket, connects both clients to that endpoint, accepts both connections with peer endpoint outputs, and closes the listener
- **THEN** each accept SHALL return a distinct server socket and the corresponding client's local endpoint
- **AND** both sides of each connection SHALL report their own local endpoint and the other side's local endpoint as their peer
- **AND** each connected socket SHALL remain usable for transfer and independent close

### Requirement: Stream byte counts

A TCP socket SHALL expose ordered stream bytes. A successful send SHALL report the count accepted locally and a successful receive SHALL report the actual byte count, at most the requested capacity regardless of send boundaries. Stream semantics follow [RFC 9293 §§2.2 and 3.7](https://www.rfc-editor.org/rfc/rfc9293.html#section-3.7).

#### Scenario: Receive a prefix

- **GIVEN** an established TCP connection with four sent bytes available to its peer
- **WHEN** the peer receives with capacity two
- **THEN** the receive SHALL succeed with one or two bytes and report that count
- **AND** the returned bytes SHALL be the prefix of the unread stream

### Requirement: Nonblocking socket readiness

A nonblocking receive with no data, EOF, or error ready and a nonblocking accept with no incoming connection or error ready SHALL report would-block. An accept that fails SHALL expose no usable accepted handle.

#### Scenario: Retry after readiness changes

- **GIVEN** a nonblocking IPv4 UDP socket with no datagram or error ready and a nonblocking TCP listener with no incoming connection or error ready
- **WHEN** the caller attempts a receive and an accept, then retries after a datagram and an incoming connection are ready without error
- **THEN** both original calls SHALL report would-block and the original accept SHALL expose no usable handle
- **AND** the retried calls SHALL return the datagram and a distinct connected handle respectively

### Requirement: Socket option values

For a supported socket option, the library SHALL accept a caller-provided value on set and return the current value on get, using the supplied option level and identifier. A length-bearing get SHALL report the actual option value size.

#### Scenario: Query address reuse state

- **WHEN** a caller sets supported socket-address reuse to enabled and queries it, then sets it to disabled and queries it again
- **THEN** the two queries SHALL report enabled and disabled respectively, with the size of each returned value when requested

### Requirement: Raw queue registration

A live raw queue SHALL accept socket registrations within its supported capacity. A successful registration SHALL supply an identity for nonblocking submissions and completion delivery using the provided callbacks, and SHALL associate the supplied application value with that identity.

#### Scenario: Registration application value

- **WHEN** a caller successfully registers a live socket with an application value and replaces the value while requesting the previous one
- **THEN** registration SHALL return an identity usable for nonblocking I/O
- **AND** replacement SHALL return the previous value
- **AND** subsequent lookup SHALL return the new value

### Requirement: Raw transfer submission

Raw receive, receive-from, send and send-to SHALL report immediate success with the actual byte count, a pending status, or a submission error. Immediate success SHALL leave no pending operation and produce no completion callback for that submission. A pending transfer SHALL remain eligible for completion by polling while outstanding.

#### Scenario: Immediate receive

- **GIVEN** a registered IPv4 UDP socket with one datagram ready and an initialized operation identity
- **WHEN** a raw receive with sufficient capacity returns immediate success
- **THEN** its return outputs SHALL contain the payload and count
- **AND** a subsequent poll SHALL deliver no completion callback for that submission

#### Scenario: Receive with no input

- **GIVEN** a registered IPv4 UDP socket with no datagram ready
- **WHEN** a raw receive is submitted using a valid idle operation identity
- **THEN** the submission SHALL report pending

#### Scenario: Flagged immediate UDP sends

- **GIVEN** the verified select or kqueue profile, separate idle registered IPv4 UDP sockets with capacity to send a small datagram immediately, and a live loopback receiver
- **WHEN** the caller submits one byte via connected send and five bytes via explicit send-to using the asynchronous option, then polls without resubmitting
- **THEN** each submission SHALL be permitted to complete immediately even with the option enabled
- **AND** an immediate success SHALL report its payload byte count and produce no completion callback

### Requirement: Raw queued receive option

In the verified select and kqueue profiles, a raw receive using the queued receive option SHALL report pending for a ready IPv4 datagram and deliver it through polling.

#### Scenario: Queue a readable datagram

- **GIVEN** one datagram is ready on a live IPv4 UDP registration with a configured receive callback
- **WHEN** the caller submits one receive with the queued receive option and polls without resubmission or cancellation
- **THEN** submission SHALL report pending
- **AND** polling SHALL deliver one callback with the datagram, byte count and original registration and operation identities

### Requirement: Raw operation identity and lifetime

An initialized or normally completed operation identity SHALL be idle and reusable. The caller SHALL retain distinct identities, data buffers and requested receive-from address outputs, including length storage, until completion or retirement. Submission byte-count storage is needed through return. The pending query SHALL distinguish outstanding work from idle state. Completion SHALL report the registration and, when supplied at submission, the operation identity.

#### Scenario: Reuse an identity after completion

- **GIVEN** a pending raw UDP receive on a live registration with a configured callback and its identity and buffer kept live
- **WHEN** the peer supplies a datagram and the caller polls with no resubmission or cancellation
- **THEN** one callback SHALL identify the original registration and operation
- **AND** after completion the identity SHALL report idle and be eligible for a new submission

### Requirement: Raw poll result

Raw queue polling SHALL accept a caller-selected wait budget, including zero for an immediate check. The return value SHALL distinguish no processed events with zero, processed events with a positive count, and polling failure with a negative result. A zero return SHALL preserve outstanding operations for later polling.

#### Scenario: Empty poll followed by one completion

- **GIVEN** an otherwise idle queue with one pending UDP receive and no data ready
- **WHEN** the caller polls with zero wait, then supplies a datagram and polls again once it is ready
- **THEN** the first poll SHALL return zero without completing the receive
- **AND** the poll that processes the single event SHALL return one and deliver its completion

### Requirement: Raw transfer completion result

A raw read or write callback SHALL report the actual transferred count as a nonnegative value or the negated operation status as a negative value. Pending receive-from SHALL supply the source endpoint when requested through retained output storage.

#### Scenario: Asynchronous datagram receive from a peer

- **GIVEN** one pending UDP receive-from on a live registration with a configured callback and its identity, data buffer, address buffer and address-length storage retained
- **WHEN** a datagram that fits the buffer arrives from a known peer and the caller polls without resubmission or cancellation
- **THEN** one callback SHALL report the payload byte count and original registration and operation identities
- **AND** the source output SHALL identify that peer

#### Scenario: Pending stream write becomes writable

- **GIVEN** one nonempty pending TCP send on a live connected registration with a configured write callback, and its identity and buffer retained
- **WHEN** the peer drains the stream, leaving the socket ready to send without error, and the caller polls without resubmission or cancellation
- **THEN** one write callback SHALL report the original registration and operation identities and the number of bytes transferred, which SHALL be positive and no greater than the submitted count

#### Scenario: Zero-byte asynchronous read

- **GIVEN** one pending positive-capacity receive on a live registration with a configured read callback and the operation identity and buffer retained
- **WHEN** an empty datagram arrives on that UDP socket or the peer of that TCP socket shuts down sending with no unread stream bytes, and the caller polls without resubmission or cancellation
- **THEN** one read callback SHALL report zero with the original registration and operation identities

### Requirement: Raw manual completion

In the verified select and kqueue profiles, manually posting a negative cancellation result for one valid pending raw read SHALL dispatch the ordinary read callback with that result before returning and clear pending state.

#### Scenario: Manually complete a pending read

- **GIVEN** one pending raw UDP read and no data ready
- **WHEN** the caller posts a negative cancellation result for that operation, subsequently supplies a datagram, and polls without submitting another receive
- **THEN** the posting call SHALL deliver exactly one read callback carrying that cancellation result and the original operation identity before returning
- **AND** the operation SHALL be idle after posting
- **AND** polling SHALL deliver no second callback for that operation

### Requirement: Raw stream accept

Raw accept on a registered TCP listener SHALL support immediate acceptance of an available connection or pending acceptance through polling. Immediate success SHALL return a distinct connected handle and requested endpoint outputs without a callback. Pending success SHALL deliver a distinct connected handle and success status with the original operation identity.

#### Scenario: Accept an available connection

- **GIVEN** an incoming TCP connection available on a registered listener
- **WHEN** a raw accept requests endpoint outputs and completes immediately
- **THEN** it SHALL return the accepted handle and requested endpoints
- **AND** the submission SHALL produce no accept callback

#### Scenario: Poll pending accept

- **GIVEN** one pending raw accept on a live TCP listener registration with a configured callback and the operation identity retained
- **WHEN** a client establishes a connection and the caller polls without resubmission or cancellation
- **THEN** one accept callback SHALL report success, the accepted handle and the original registration and operation identities

### Requirement: Raw connect

Raw connect SHALL use a registration and destination without an operation identity. Immediate success SHALL complete without a callback. A pending TCP connect completed by polling SHALL report its final status with the original registration in its connect callback.

#### Scenario: Immediate UDP peer selection

- **GIVEN** the verified select or kqueue profile and a registered IPv4 UDP socket with an available loopback destination
- **WHEN** raw connect selects that peer
- **THEN** it SHALL return immediate success and enable destination-free sends to the selected peer
- **AND** it SHALL produce no connect callback

#### Scenario: Pending TCP connection

- **GIVEN** one pending raw TCP connect on a live registration with a configured callback and a reachable IPv4 loopback listener
- **WHEN** the caller polls while the listener remains available, without resubmitting or cancelling the connection
- **THEN** one connect callback SHALL report success with the original registration

#### Scenario: Poll loopback connection refusal

- **GIVEN** a verified select or kqueue profile and one pending raw TCP connect on a live registration with a configured callback, targeting a freshly released IPv4 loopback ephemeral port where no listener is present
- **WHEN** the caller polls an otherwise idle queue with no other ready event and without resubmission or cancellation
- **THEN** the poll that reports the refusal SHALL report one event
- **AND** one connect callback SHALL report failure with the original registration

### Requirement: Raw registration retirement

The caller SHALL stop submissions, retire work that has operation identities, and coordinate unregister with any running callbacks. Unregister SHALL release the registration and SHALL close the socket in verified select and kqueue profiles. A keyless connect MAY still be pending at unregister. The caller SHALL destroy the quiescent queue after retiring registrations and before releasing its backing resources.

#### Scenario: Unregister after clearing

- **GIVEN** a verified select or kqueue queue with one UDP registration, one pending receive and no callbacks in flight
- **WHEN** the caller stops submissions, clears the registration and unregisters the socket
- **THEN** the registration SHALL be released and the registered socket closed
- **AND** the resulting quiescent queue SHALL be eligible for destruction before its backing resources are released

#### Scenario: Unregister with only a pending connect

- **GIVEN** a verified select or kqueue queue with one live TCP registration whose connect is pending, with no outstanding work that has an operation identity and no callbacks in flight
- **WHEN** the caller stops submissions and unregisters the socket
- **THEN** unregister SHALL release the registration and close the socket without requiring retirement of an operation identity for the connect

### Requirement: Raw callback concurrency policy

A raw registration SHALL inherit the queue's default callback concurrency policy when registered. The caller SHALL be able to change that registration's policy. With concurrency disabled for a registration, poll callbacks for that registration SHALL be serialized. With concurrency enabled, independent callbacks on that registration MAY overlap.

#### Scenario: Serialized callbacks for one registration

- **GIVEN** a queue whose default policy disables concurrency and a registration that inherits it
- **WHEN** multiple threads poll and dispatch independent completions for that registration
- **THEN** no two of its poll callbacks SHALL execute concurrently

### Requirement: Active socket creation

The library SHALL support creating an active handle from a live socket, a live queue, callbacks and an application context. The associated context SHALL be available to callbacks.

#### Scenario: Callback context lookup

- **GIVEN** a bound IPv4 UDP socket and a live queue
- **WHEN** the caller creates an active socket with a supplied context and configured receive-from callback, starts receive-from, supplies a nonempty datagram that fits, and polls after it is ready
- **THEN** creation SHALL return a live active handle
- **AND** the receive callback SHALL be able to retrieve the supplied context from that handle

### Requirement: Active bound UDP creation

Successful active UDP creation with a bind endpoint SHALL bind the socket and report the bound endpoint when requested, including the selected port if the input port is zero.

#### Scenario: Create and bind an active UDP socket

- **WHEN** an active IPv4 UDP socket is successfully created with an explicit loopback address, port zero and a requested bound endpoint output
- **THEN** the output SHALL provide the loopback address and a nonzero port

### Requirement: Active receive continuation

One successful start SHALL enable polling to deliver successive stream read or datagram receive-from callbacks. Returning true SHALL continue the receive chain, and false SHALL end that chain. With one outstanding receive, false SHALL end subsequent receive callbacks for that start. The caller SHALL retain supplied receive buffers of the configured capacity while receiving.

#### Scenario: Stop after the second datagram

- **GIVEN** an active IPv4 UDP socket with one outstanding receive allowed and a retained caller-provided receive buffer
- **WHEN** the caller starts receive-from once, makes two nonempty datagrams that fit the buffer ready one at a time and polls after each, with the first callback returning true and the second returning false, then makes a third datagram ready and polls again
- **THEN** the first two datagrams SHALL produce separate callbacks using the supplied receive buffer
- **AND** the third datagram SHALL produce no receive callback for that start

#### Scenario: Start a read with stream data already available

- **GIVEN** the verified default select profile and a live active TCP socket with a configured read callback, one outstanding read allowed and stream bytes already ready
- **WHEN** the caller starts the read and then polls its queue
- **THEN** the start SHALL succeed without invoking the read callback before returning
- **AND** polling SHALL deliver a positive prefix of the ready stream bytes within buffer capacity and its count through the read callback

### Requirement: Active stream read remainder

The active stream read callback SHALL expose read status, the available buffer and byte count, and a way to report a remainder length. The caller SHALL be able to move unconsumed bytes to the start of the buffer and retain them for delivery with later bytes. A read error with no remainder MAY report an absent buffer.

#### Scenario: Continue reading with retained bytes

- **GIVEN** an active TCP socket started with one outstanding read and a buffer with space for additional bytes
- **WHEN** a callback moves a positive-length suffix smaller than the buffer capacity to the start, reports its length and returns true, and the caller polls after the peer sends more bytes
- **THEN** the next data callback SHALL present the saved suffix followed by the newly read bytes

### Requirement: Active stream read EOF

In the verified default select profile with one outstanding active stream read, an orderly peer write shutdown SHALL produce a read callback reporting EOF after all new bytes have been delivered. The callback SHALL include any saved remainder.

#### Scenario: EOF with a saved remainder

- **GIVEN** a live active TCP socket with one outstanding read and no unread data apart from a positive remainder smaller than the buffer capacity, reported by a prior callback that returned true
- **WHEN** the peer shuts down its sending direction without sending more bytes and the caller subsequently polls
- **THEN** the read callback SHALL report EOF and provide the saved bytes and their length

### Requirement: Active datagram receive result

An active UDP receive-from callback SHALL provide the datagram payload and byte count, sender endpoint and actual endpoint size when a complete datagram fits the configured receive buffer. If the callback reports a receive error, it SHALL provide absent packet data and count zero.

#### Scenario: Datagram sender metadata

- **GIVEN** an active IPv4 UDP receiver started with sufficient receive capacity
- **WHEN** a known loopback sender sends a nonempty datagram and polling dispatches the receive
- **THEN** the callback SHALL report success with that payload, its byte count, and the sender endpoint and actual endpoint size

#### Scenario: Receive error delivery

- **WHEN** an active UDP receive-from callback reports a receive error
- **THEN** it SHALL report absent packet data and count zero

### Requirement: Active stream accept continuation

One successful accept start on a bound listening active stream socket SHALL enable accept callbacks. Successful callbacks SHALL deliver distinct connected sockets with the peers' endpoints and endpoint sizes. Returning true SHALL continue the accept chain and false SHALL end that chain. Each accepted socket SHALL have a lifecycle independent of the listener.

#### Scenario: Accept twice and stop

- **GIVEN** a listening active TCP socket configured with one outstanding accept
- **WHEN** the caller starts accept once and polls for successive connections, returning true from the first accept callback and false from the second
- **THEN** each of the two callbacks SHALL provide a distinct connected socket and the corresponding peer endpoint and endpoint size
- **AND** another connection SHALL produce no accept callback for that start when polled after the second callback

### Requirement: Active stream accept error status

A status-aware active accept callback invoked for a failed accept SHALL expose the operation error status.

#### Scenario: Pending accept reports a failure

- **GIVEN** a listening active stream socket with the status-aware accept callback configured
- **WHEN** an accept failure is delivered to that callback
- **THEN** the callback SHALL expose a failure status

### Requirement: Active stream connect

Active TCP connect SHALL take a destination endpoint and address length and return immediate success, pending, or immediate failure. Immediate success SHALL leave the socket connected. Immediate return of success or failure SHALL produce no later connect callback. Pending connect SHALL report its eventual result in a callback while the active socket remains live.

#### Scenario: Pending connect succeeds

- **GIVEN** one pending connect on a live active IPv4 TCP socket with a configured connect callback and a reachable loopback listener
- **WHEN** the caller polls while the listener remains available, without resubmitting the connect or closing the active socket
- **THEN** one connect callback SHALL identify the original active socket and report success

#### Scenario: Pending connect refused

- **GIVEN** one pending connect on a live active IPv4 TCP socket with a configured connect callback, targeting a loopback endpoint that refuses connections
- **WHEN** the caller polls without resubmitting the connect or closing the active socket
- **THEN** one connect callback SHALL identify the original active socket and report failure

### Requirement: Active send submission and completion

Active send SHALL take a buffer, byte count and operation identity. Datagram send-to SHALL also take a destination and address length. Immediate success SHALL report the count without a callback. Immediate failure SHALL return an error. A pending nonempty send SHALL report a positive count or negative status in its callback with the original identity. The caller SHALL initialize a distinct identity and retain it and the buffer through the pending send callback, including during close.

#### Scenario: Immediate active datagram send

- **WHEN** an active IPv4 UDP send-to of a nonempty datagram returns immediate success
- **THEN** the submission SHALL report the sent byte count
- **AND** subsequent polls SHALL deliver no completion callback for that send

### Requirement: Active whole stream send

With the default whole-data option, successful asynchronous active TCP send completion SHALL report the full requested byte count after all requested bytes are accepted locally. If the operation fails after partial transfer, the callback SHALL report failure. The option SHALL disable callback concurrency on that active socket.

#### Scenario: Complete a send after partial progress

- **GIVEN** a live active TCP socket with the default whole-data option, a configured send callback and one pending nonempty send after partial progress, with its buffer and operation identity retained
- **WHEN** the peer continues draining the stream and the caller polls without resubmitting the send or closing the active socket
- **THEN** one send callback SHALL identify the original active socket and operation and report the full requested count

### Requirement: Active callback concurrency policy

When whole-data send is disabled, active socket configuration SHALL allow inheriting, enabling or disabling the queue's callback concurrency policy for the registration. When callback concurrency is enabled and whole-data send is disabled, independent callbacks MAY overlap.

#### Scenario: Disable concurrent callbacks

- **GIVEN** an active socket with whole-data send and callback concurrency disabled, on a queue whose default permits concurrency
- **WHEN** multiple independent operations on that active socket become ready for dispatch and multiple threads poll the queue
- **THEN** its poll callbacks SHALL be serialized

### Requirement: Active socket close

Closing an active socket SHALL release its registration and close the underlying socket. A callback SHALL be able to close its active socket and return false. The caller SHALL keep its active socket resources and callback context live through close.

#### Scenario: Close during a datagram callback

- **GIVEN** an active IPv4 UDP socket with one receive chain
- **WHEN** the caller closes the active socket inside a receive callback and returns false
- **THEN** close SHALL release the registration and close the socket
- **AND** the receive chain SHALL stop

### Requirement: Active ready UDP receive on close

In the verified default select profile, closing an active IPv4 UDP socket before polling a ready receive SHALL suppress that receive callback when close and polling do not race.

#### Scenario: Close before dispatching a ready datagram

- **GIVEN** an active IPv4 UDP socket with one pending receive and a datagram ready but undispatched
- **WHEN** the sole polling thread closes the active socket and then polls its queue
- **THEN** the receive callback SHALL occur neither during close nor during the later poll

### Requirement: Active pending stream send on close

In the verified default select profile, closing an active TCP socket with one pending send SHALL dispatch one send callback with the original operation identity and a negative cancellation status before close returns when close and polling do not race. The caller SHALL retain the pending send's buffer and identity through close.

#### Scenario: Close with an outstanding send

- **GIVEN** a single pending nonempty active TCP send with retained buffer and operation identity, and a peer that is not draining the stream
- **WHEN** the sole polling thread closes the active socket and subsequently polls the queue
- **THEN** the send callback SHALL run once before close returns with the original operation identity and a negative cancellation status
- **AND** later polling SHALL produce no second callback for that send
