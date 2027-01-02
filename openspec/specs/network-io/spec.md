# network-io Specification

## Purpose
Provide owned Go sockets and counted network transfers behind the SIP transport boundary.

## Requirements

### Requirement: Socket binding and ownership

The socket boundary SHALL bind typed UDP and enabled TCP endpoints using the requested network family. Binding port zero SHALL report the chosen port. Conflicting exclusive binds SHALL fail. Closing a socket SHALL release its ownership. Disabled TCP listen or dial SHALL fail without acquiring a socket.

#### Scenario: Bind, conflict and reuse an IPv4 endpoint (handoff network-io 1–3, 9)

- **WHEN** a caller binds IPv4 loopback on port zero and attempts another ordinary UDP bind to the resulting endpoint
- **THEN** the first bind SHALL report a nonzero port and the conflicting bind SHALL fail
- **AND** a fresh bind SHALL succeed after closing the first socket

#### Scenario: Disable TCP (handoff network-io 1)

- **WHEN** a caller attempts a TCP listen or dial while TCP is disabled
- **THEN** the operation SHALL fail with no new handle

### Requirement: Counted datagrams and peer identity

Each successful UDP write SHALL submit a single datagram locally and count its payload bytes. Each successful read SHALL consume exactly one datagram and report its typed source endpoint, original size and admitted prefix count. An empty datagram SHALL remain distinguishable from an error. A packet larger than the receive limit SHALL be marked truncated and no excess SHALL remain queued as another read. The boundary SHALL reject payloads beyond the conventional UDP length field limit.

#### Scenario: Receive typed byte boundaries (handoff network-io 4–5)

- **WHEN** a receiver reads a datagram exactly as large as its limit, a larger datagram, and an empty datagram in separate transfers
- **THEN** it SHALL distinguish the exact fit from truncation and the empty packet
- **AND** each result SHALL report the sender and no truncation suffix SHALL reappear

### Requirement: Independent TCP connections and stream counts

A TCP listener SHALL support successive accepts of distinct connections with typed local and remote addresses. Accepted connections SHALL remain usable after the listener closes. Stream transfers SHALL report their actual local counts. Reads SHALL expose an ordered stream prefix within capacity regardless of send boundaries.

#### Scenario: Accept two and close the listener (handoff network-io 6–7)

- **WHEN** two clients connect to a loopback listener and are accepted separately
- **THEN** each connection SHALL expose addresses corresponding to its peers
- **AND** each connection SHALL remain usable for bounded reads, writes and close after listener close

### Requirement: Go deadline and close cancellation

Blocking socket operations SHALL use standard Go deadlines and close interruption. TCP connect SHALL honor context cancellation during establishment. Failed accept SHALL return no connection. Standalone native handle creation, would-block probes and numeric option readback are outside the adapted contract.

#### Scenario: Interrupt and retry blocking socket operations (handoff network-io 8–9)

- **WHEN** receive or accept times out while no datagram or connection is pending
- **THEN** the operation SHALL expose a timeout and admit no transfer or handle
- **AND** after clearing the deadline the same socket SHALL accept a later packet or connection
- **AND** closing the owning socket SHALL interrupt any remaining blocked I/O

### Requirement: Bounded registration and reusable operation identity

An internal socket service SHALL bound admitted registrations, pending operations and byte spans. An admitted registration SHALL own its socket and keep its identity through completion. An operation token SHALL identify at most one live occurrence across services and SHALL become reusable after its inline result or callback completes. Caller application state MAY be captured by completion closures.

#### Scenario: Acquire, reject and reuse identity (handoff network-io 10, 13)

- **WHEN** a caller attaches an owned socket and submits an operation token with a live buffer and completion closure
- **THEN** the result SHALL identify the registration and original operation
- **AND** an overlapping use of that token or a submission beyond the configured limits SHALL be rejected before I/O
- **AND** the token SHALL become reusable after result delivery

### Requirement: Inline and automatically completed transfers

An admitted inline transfer SHALL return its actual count and error without a completion callback. An admitted asynchronous transfer SHALL report pending and deliver exactly one completion without polling, even when ready at submission. Transfer results SHALL distinguish errors from byte counts, typed datagram peers and empty UDP from stream EOF.

#### Scenario: Inline send and pending receive (handoff network-io 11–12, 14–15)

- **WHEN** a caller submits a UDP send inline and requests a deferred receive for ready input
- **THEN** the send SHALL return its count without any later callback
- **AND** the receive SHALL complete once without further submissions or polling and report its peer and payload count

#### Scenario: Preserve stream progress under failure (handoff network-io 15)

- **WHEN** an active stream operation yields a nonzero count together with an error
- **THEN** its result SHALL keep the count and separate error
- **AND** an empty UDP packet SHALL still have a successful counted result and sender identity

### Requirement: Cancellable operation and ownership of establishment

Cancellation before an operation's dispatch claim SHALL interrupt or retire the operation and report one cancellation result. No second completion SHALL follow. Inline or pending accept SHALL transfer a distinct successful connection. UDP peer association SHALL permit destination-free writes. TCP connect SHALL keep the connect registration identity and transfer a connection only if successful. A connection whose result loses to cancellation SHALL be closed.

#### Scenario: Cancel a live receive and accept or dial a separate stream (handoff network-io 16–18)

- **WHEN** a blocked datagram operation is canceled and a separate connect or accept succeeds
- **THEN** the canceled operation SHALL deliver one canceled result and retire
- **AND** the successful stream result SHALL transfer one usable connection to its recipient
- **AND** context cancellation and connection refusal SHALL produce a terminal failure without transferring a handle

### Requirement: Retirement and registration-local callback policy

Retiring a registration SHALL stop admission, interrupt work and close its socket. Completion and callback ownership SHALL be quiescent before retirement is reported done. Retirement SHALL be safe to initiate from a callback. Registrations SHALL inherit a default concurrency policy and support changing it for subsequent dispatch claims. Serialized callbacks within one registration SHALL avoid overlap while unrelated registrations can progress independently.

#### Scenario: Retire while completions are pending (handoff network-io 19–20)

- **WHEN** a caller closes a registration with a blocked operation or starts retirement from a callback
- **THEN** no new work SHALL be admitted and the socket SHALL be closed
- **AND** the registration SHALL report done after all its accepted work returns
- **AND** a serialized registration SHALL have no overlapping callbacks after its serialized policy takes effect

### Requirement: Active attachment and automatic receive chains

An active socket SHALL attach an owned registration and support binding an ephemeral UDP endpoint. Receive and accept chains SHALL start automatically and continue while their callback requests continuation. Callbacks MAY use application state in closures. A complete datagram SHALL report its payload and typed peer, and an error SHALL supply no packet. Each successful accept SHALL transfer a distinct stream independent of the listener.

#### Scenario: Continue and stop active input (handoff network-io 21–23, 26–28)

- **WHEN** a caller starts a UDP receive or TCP accept chain and allows one continuation
- **THEN** the chain SHALL deliver successive results with correct peer data and then stop when its callback declines continuation
- **AND** an error SHALL provide its cause and transfer no packet or connection

### Requirement: Stream remainder and terminal receive

An active stream chain SHALL preserve the remainder moved to the start of its buffer while reading further data. Data returned together with a stream error SHALL be delivered before the terminal status. EOF delivery SHALL include any saved remainder.

#### Scenario: Receive with saved bytes at EOF (handoff network-io 24–25)

- **WHEN** a TCP handler retains a suffix, receives more stream bytes and then encounters EOF
- **THEN** the next data result SHALL begin with the saved suffix
- **AND** the terminal result SHALL include any remainder saved by the preceding data callback

### Requirement: Active connect and counted sends

The active transport SHALL retain its identity across TCP establishment and deliver either one inline result or one pending completion. UDP sends SHALL preserve each datagram's local count. A whole stream send SHALL serialize active callbacks and complete after all bytes are locally accepted or report an error with actual progress. With partial writes selected, the configured registration-local callback policy SHALL apply.

#### Scenario: Complete or fail a whole stream write (handoff network-io 29–32)

- **WHEN** an active caller establishes a stream and sends a buffer whose first write accounts for only part of its bytes
- **THEN** a whole send SHALL continue in order and deliver its full count on success
- **AND** a later write error SHALL report failure with the actual partial count

### Requirement: Active close and delivery ownership

Closing an active socket SHALL stop admission and release its owned resource. An active callback SHALL be able to initiate close. Unclaimed receive callbacks SHALL be suppressed when close wins. A non-racing close with an outstanding send SHALL complete its single terminal cancellation before return. The operation identity and buffer SHALL remain live through that completion.

#### Scenario: Close around active callbacks (handoff network-io 33–35)

- **WHEN** close wins before an active receive dispatch claim or wins an outstanding send while no callback is running
- **THEN** the receive SHALL be suppressed and the admitted send SHALL deliver one canceled result before non-racing close returns
- **AND** shutdown initiated from a running callback SHALL complete without deadlocking that callback

### Requirement: Bounded prepared UDP write waiting

Independent prepared UDP sends on a live endpoint registration SHALL allow waiting for the occupied write direction within the configured operation and byte budgets. A waiting send SHALL retain caller ownership until its commit succeeds. Cancellation, pause or retirement before commit SHALL prevent transfer and release reservations. Individual write deadlines SHALL be isolated.

#### Scenario: Submit concurrent datagrams

- **GIVEN** a UDP registration with a write slot occupied by a prepared send and capacity for another prepared send
- **WHEN** an independent caller submits the second prepared datagram
- **THEN** it SHALL wait for the write slot and return its own counted result
- **AND** a submission beyond the configured limits SHALL reject before transfer

#### Scenario: Cancel queued work before acceptance

- **WHEN** a queued write is canceled or the registration is quiesced or closed before its commit
- **THEN** its commit SHALL NOT run and all its reservations SHALL be released
- **AND** cancellation of one write SHALL NOT corrupt the deadline or result of another write
