## ADDED Requirements

### Requirement: Bounded host lookup

Host lookup SHALL return a positive count of valid addresses matching the requested family, limited by the caller's writable extent. An unspecified family SHALL permit both available families. Results SHALL have port zero and stay independent of subsequent lookups. A failed or cancelled lookup SHALL preserve the destination.

#### Scenario: Controlled lookup results and counted storage (handoff network-addresses 27–30, 36)

- **WHEN** a caller uses unspecified and explicit family selection with a resolver providing both families, then repeats the lookup using a shorter result slice
- **THEN** the results SHALL match the selection and fit within the supplied extent
- **AND** the unused bytes or values and any earlier results in separate storage SHALL remain intact
- **AND** a cancelled lookup SHALL report its cause without writing a result

### Requirement: Numeric lookup and resolver profiles

Numeric lookup SHALL retain the literal's family when requested or left unspecified. A cross-family numeric result SHALL be accepted only when the resolver supplies it in the target family. Disabling IPv6 endpoint parsing SHALL leave numeric IPv6 lookup available.

#### Scenario: Lookup of native and mapped loopbacks (handoff network-addresses 33–35)

- **WHEN** callers look up numeric loopbacks in their own families, with family unspecified, or request a different family
- **THEN** matching literals SHALL retain their identity
- **AND** a resolver-provided mapped IPv6 value SHALL be preserved and an unavailable target family SHALL cause failure

### Requirement: Endpoint family conversion

Same-family conversion SHALL preserve complete endpoint metadata. Cross-family conversion SHALL require an address supplied in the requested family and preserve the source port. A missing target address SHALL return no usable endpoint.

#### Scenario: Same-family identity, mapped conversion and unavailable family (handoff network-addresses 24–26)

- **WHEN** the caller converts a scoped value within its family, converts an IPv4 endpoint with a resolver-provided mapped answer, or requests a family for which no address is available
- **THEN** same-family conversion SHALL retain scope and flow
- **AND** cross-family success SHALL retain the original port
- **AND** the unavailable case SHALL return an error

### Requirement: Local host and loopback interface values

The host-name query SHALL return the operating system's host name when available. A loopback interface query SHALL return a local loopback address of the requested family when available, and SHALL make the unchanged numeric destination available separately. The query SHALL require no name resolution.

#### Scenario: Inspect local loopback and discard optional destination (handoff network-addresses 37–38)

- **WHEN** the caller queries the host name and a numeric loopback destination of an available family
- **THEN** it SHALL receive the platform host name and a matching local interface address
- **AND** the destination SHALL be preserved and the source result SHALL be usable by itself
