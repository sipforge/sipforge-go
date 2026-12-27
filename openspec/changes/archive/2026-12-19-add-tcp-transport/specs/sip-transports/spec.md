## ADDED Requirements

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
