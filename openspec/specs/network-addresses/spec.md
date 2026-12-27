# network-addresses Specification

## Purpose
Represent numeric addresses and endpoint values with explicit family, port, zone and flow semantics.

## Requirements

### Requirement: Numeric address values

Numeric conversion SHALL recognize the valid address literal forms of the selected family and reject malformed literals. Exposed binary address bytes SHALL use network order. Numeric rendering SHALL round trip within the original family.

#### Scenario: Equivalent forms, network bytes and malformed input (handoff network-addresses 1–4)

- **WHEN** a caller converts equivalent IPv6 spellings, a mixed IPv6 literal, dotted-decimal IPv4 and IPv4 broadcast
- **THEN** the values SHALL match the supplied bytes and preserve their families
- **AND** out-of-range IPv4 octets and repeated IPv6 compression SHALL be rejected

### Requirement: Endpoint splitting and conversion

Split-only parsing SHALL return host text, family and numeric port without name resolution. The full parser SHALL convert literal hosts and wildcard forms and SHALL require a matching-family address for resolved hostnames. A disabled IPv6 endpoint profile SHALL reject full IPv6 conversion while IPv6 split and numeric operations remain usable.

#### Scenario: Numeric families, hostname conversion and IPv6 policy (handoff network-addresses 5–8, 14–16, 20)

- **WHEN** callers split or fully parse IPv4, bracketed IPv6, a scoped link-local literal, an unresolvable hostname or a wildcard
- **THEN** split-only parsing SHALL preserve host text and omit enclosing brackets
- **AND** full parsing SHALL preserve address, port and zone, reject unresolved hosts, and reject IPv6 when disabled or IPv4 is requested
- **AND** an omitted or empty port SHALL default to zero

### Requirement: Decimal ports and IPv6 ambiguity

Ports SHALL accept one to five unsigned decimal digits through 65535, including leading zeroes, and reject signs, spaces, service names and values outside the range. A complete unbracketed IPv6 literal SHALL be interpreted entirely as the host. Brackets SHALL disambiguate an explicit IPv6 port. The full IPv6 inference profile SHALL accept the documented unbracketed wildcard compatibility forms.

#### Scenario: Compare bare, bracketed and legacy forms (handoff network-addresses 9–13)

- **WHEN** the caller parses a complete bare IPv6 literal with a decimal-looking last group, a bracketed IPv6 literal with a port and the legacy wildcard forms
- **THEN** the bare literal SHALL retain its complete host with port zero
- **AND** the bracketed and legacy wildcard cases SHALL preserve the requested port
- **AND** an unmatched opening bracket SHALL be rejected

### Requirement: Counted endpoint rendering

Endpoint rendering SHALL control inclusion of the port and IPv6 brackets independently. When port output is selected it SHALL include zero. IPv4 rendering SHALL be independent of the bracket option. Successful rendering with sufficient caller storage SHALL write only the output bytes and preserve neighboring bytes.

#### Scenario: Exact-capacity round trip (handoff network-addresses 17–19)

- **WHEN** the caller renders IPv4 with port and unscoped IPv6 with brackets and port
- **THEN** the text SHALL parse back to the same family, address and port
- **AND** exact capacity SHALL suffice for counted output without writing into its guard

### Requirement: Endpoint identity and copies

Unscoped endpoint comparison SHALL distinguish families and order by address before unsigned port within a family. Address-only copying within a family SHALL preserve the destination's port, zone and flow. A complete copy SHALL include all metadata. Port replacement SHALL preserve the address and family. Wildcard detection SHALL be independent of port.

#### Scenario: Preserve metadata and address identity (handoff network-addresses 21–23, 31–32)

- **WHEN** callers compare native IPv4 with a mapped IPv6 endpoint, compare same-address ports, and copy scoped IPv6 endpoint data
- **THEN** families SHALL stay distinct and port order SHALL be unsigned
- **AND** address-only edits SHALL retain destination metadata while a complete copy retains the source metadata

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
