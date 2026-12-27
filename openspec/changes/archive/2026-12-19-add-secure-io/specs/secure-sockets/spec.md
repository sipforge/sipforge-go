## ADDED Requirements

### Requirement: Bounded TLS plaintext receive

An established secure stream SHALL support a single bounded plaintext receive chain using either caller-owned or allocated storage. An accepted stream SHALL remain usable after listener retirement. Callback data SHALL provide the received length independently of TLS record boundaries. The chain SHALL support a moved suffix and stop when the callback declines continuation.

#### Scenario: Exchange and retain plaintext after listener closure

- **GIVEN** independently owned client and accepted streams and a listener that has closed
- **WHEN** each side reads and sends distinct plaintext and one callback preserves a suffix before later bytes arrive
- **THEN** each side SHALL receive the correct byte order and the continuing callback SHALL see the saved suffix followed by new bytes

### Requirement: Counted TLS plaintext send

A secure send SHALL distinguish rejection, inline completion and asynchronous admission. It SHALL preserve local plaintext progress and the asynchronous operation identity. A successful whole send SHALL report the full length. The caller SHALL retain the input and operation through completion. A failed backend TLS write SHALL prevent further use of that stream for sends.

#### Scenario: Complete inline and pending sends

- **WHEN** an inline send and an admitted asynchronous send run on the established stream
- **THEN** inline completion SHALL provide its result without triggering its callback
- **AND** asynchronous completion SHALL report once with the original operation and actual plaintext count

### Requirement: TLS stream termination and alert ownership

Forced retirement SHALL suppress undispatched reads and complete a non-racing pending send before close returns. A continuing read SHALL report peer termination once, after offering any final bytes. A terminal EOF callback SHALL receive nil plaintext even when an earlier callback retained bytes. An admitted orderly close SHALL send the TLS closure alert before retiring the transport unless a failure or cancellation interrupts it.

#### Scenario: Observe local or peer close

- **WHEN** one stream closes normally through orderly TLS shutdown
- **THEN** a live peer SHALL be able to receive the closure alert and its continuing read SHALL report EOF
- **AND** an EOF result alone SHALL NOT count as evidence that the peer received a TLS alert

#### Scenario: Respond to a TLS 1.2 closure alert

- **GIVEN** a TLS 1.2 peer sending a closure alert while keeping its transport open
- **WHEN** an established stream reads the alert
- **THEN** it SHALL stop further application writes and attempt a TLS closure reply before retirement
- **AND** a continuing read SHALL report EOF once with nil plaintext

#### Scenario: Force retirement before dispatch

- **GIVEN** an admitted send or an armed receive with no callback running
- **WHEN** the owner forces retirement
- **THEN** the send completion SHALL preserve its operation identity and report cancellation before close returns
- **AND** the unclaimed receive callback SHALL be suppressed
