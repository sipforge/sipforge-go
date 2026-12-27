## Purpose

Provide owned Go sockets and counted network transfers behind the SIP transport boundary.

## ADDED Requirements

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
