# secure-sockets Specification

## Purpose

Define configured TLS stream establishment, certificate verification, owned plaintext I/O and closure for SIP signaling over the Go transport backend.

## Requirements

### Requirement: Configured TLS endpoint policy

Secure streams SHALL support backend-supported protocol bounds and cipher selections, explicit TCP family, configurable trust and credentials, independent SNI, an owned handshake deadline, and optional mutual authentication. Whole-data mode SHALL force serial callback dispatch over an inherited concurrent policy. Unsupported options SHALL be rejected explicitly. The configured version range and actual selected version and cipher SHALL be available separately.

#### Scenario: Establish with configured TLS 1.2 and trust-only credentials

- **GIVEN** an IPv4 listener with a matching key and certificate, a Go-supported TLS 1.2 suite and an ephemeral port
- **WHEN** a client with the issuing trust anchor and correct reference identity dials that bound port
- **THEN** both endpoints SHALL report success, actual socket addresses, TLS 1.2 and the selected cipher
- **AND** the client SHALL expose the server certificate and the server SHALL show no presented client certificate

#### Scenario: Require a verified client identity

- **GIVEN** a server requiring client credentials and an explicit client trust pool
- **WHEN** otherwise compatible clients present a trusted client credential, omit it or present an untrusted one
- **THEN** only the trusted credential SHALL pass server authentication policy

### Requirement: Local TLS establishment and cancellation

Dial and accept SHALL use independently owned local results. An admitted operation SHALL report either inline completion or pending with exactly one asynchronous callback. Pending attempts SHALL remain unestablished until their local checks pass. A failure SHALL deliver no stream. Caller cancellation, service shutdown and handshake timeout SHALL terminate pending local work. An established accepted stream SHALL be independent of listener retirement.

#### Scenario: Run pending and inline establishment

- **WHEN** an admitted inline negotiation finishes or a pending negotiation later completes
- **THEN** the former SHALL return its result without a callback and the latter SHALL deliver one callback with its originating attempt
- **AND** the result SHALL distinguish local success, incompatible negotiation and canceled work

#### Scenario: Observe independent peer results

- **GIVEN** a trusted TLS peer and a trust-only client expecting a mismatching identity
- **WHEN** the server completes locally before receiving the client's teardown
- **THEN** the server SHALL report a successful accept while the client SHALL fail locally with an identity diagnostic

### Requirement: Authenticated server identity and diagnostics

The outgoing profile SHALL authenticate both certificate chain and reference identity before making a stream available. The caller SHALL configure trust roots, reference identity and optional SNI independently. Diagnostics SHALL distinguish verification from operation outcomes and support bounded caller-supplied output.

#### Scenario: Apply independent roots, identity and SNI

- **WHEN** compatible attempts vary trust roots, DNS or IP reference identity and SNI separately
- **THEN** only a valid trust path and matching reference SHALL pass the outgoing policy
- **AND** the server SHALL observe SNI only for the configured DNS SNI and SHALL observe no SNI for an empty or IP-valued setting
- **AND** trust, absent identity and name mismatch SHALL provide typed diagnostics on the appropriate local failure

#### Scenario: Preserve native backend verification policy

- **GIVEN** a Go backend with a native FIPS verification policy
- **WHEN** a caller supplies a compatible SNI and reference identity
- **THEN** the client SHALL preserve native verification and the configured reference identity check
- **AND** settings incompatible with native verification SHALL be rejected before attempting negotiation

#### Scenario: Check DNS and IP names against subject alternative names

- **WHEN** certificates present exact DNS SANs, IP SANs, whole or partial wildcard labels, or a subject common name only
- **THEN** DNS SAN comparison SHALL be case insensitive and IP addresses SHALL use IP SAN equality
- **AND** a wildcard SHALL match one whole leftmost label and have at least two suffix labels
- **AND** the subject common name SHALL be excluded

### Requirement: Bounded pre-establishment verification hook

A configured application verifier SHALL receive its local role, attempt identity and a stable verification snapshot before local establishment. Veto SHALL abort negotiation. A bounded number of callbacks MAY run concurrently. Cancellation, timeout or retirement SHALL prevent local publication while a hook remains pending. A late return SHALL release only its hook capacity.

#### Scenario: Time out a stalled verifier

- **GIVEN** a negotiation that reaches a blocked verification hook and fills the configured verification capacity
- **WHEN** the handshake times out or is canceled and a second operation requests a verifier
- **THEN** the first SHALL produce a single failure and the second SHALL observe exhaustion until the first callback actually returns
- **AND** the late result SHALL neither establish a stream nor replace the original diagnostic

#### Scenario: Veto establishment before disclosing a client credential

- **GIVEN** an outgoing client with a local certificate and key, and a server trusted by the client with a matching identity
- **WHEN** the application verifier vetoes this connection
- **THEN** the client SHALL report a local failure and SHALL withhold its certificate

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
