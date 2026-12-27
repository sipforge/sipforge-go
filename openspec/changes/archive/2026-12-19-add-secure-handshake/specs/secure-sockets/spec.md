## ADDED Requirements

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
