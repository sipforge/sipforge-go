## ADDED Requirements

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

The endpoint SHALL submit a response using a live immediate route or the owned host candidate derived from the received request. An IPv4 symmetric UDP response SHALL use the socket and peer of the request. A UDP host route SHALL use the selected Via host and advertised port. Combined response preparation and sending SHALL preserve source fields and counted body ownership.

#### Scenario: Follow the observed or advertised response port

- **WHEN** the caller submits responses for UDP requests with and without symmetric rport routing
- **THEN** an immediate response SHALL use the receiving socket and actual peer port
- **AND** a host response SHALL use the advertised Via port
- **AND** the sent response SHALL retain its prepared Via rows

#### Scenario: Prepare and send with extra fields and body

- **WHEN** the caller submits a combined response for a received request with a status, extra field and counted body
- **THEN** the peer SHALL receive those values while the source header list remains intact

### Requirement: Counted raw endpoint submission

Raw submission SHALL send exact counted bytes without structured transmit callbacks. Explicit immediate success SHALL return a count without a callback. Pending explicit work SHALL complete once. Raw URI submission SHALL use SIP location and report immediate or deferred completion if supplied. Pending URI work SHALL own its bytes from acceptance.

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
