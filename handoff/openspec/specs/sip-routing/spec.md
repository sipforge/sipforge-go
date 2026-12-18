# sip-routing Specification

## Purpose

Define the calculated destinations for SIP requests and responses, request route set preparation and restoration, and the resolution of SIP server locations. The routing operations use the existing SIP URI, header, transport and DNS contracts.

Destination inspection, preparation and response address calculation report their status and destination during the call, before DNS resolution or any send attempt. Built-in resolution applies when no application resolver is installed. A positive destination port is explicit and zero is unspecified. DNS query rules describe logical lookups. Wire-question scenarios assume cold cache keys, no shared pending exchange, and no usable Additional answers unless stated otherwise.

## Requirements

### Requirement: Read-only request destination selection

Inspection of a prepared request SHALL use the URI of its current first Route value, or its current Request-URI when there are no Route values. Inspection SHALL preserve the Request-URI and Route set.

#### Scenario: Inspect a strict first Route
- **GIVEN** a request with target T and ordered Route values S and L, with S strict
- **WHEN** the caller inspects its destination
- **THEN** the destination SHALL be derived from S
- **AND** the Request-URI SHALL remain T and the Route values SHALL remain S and L in that order

#### Scenario: Inspect a request without routes
- **WHEN** the caller inspects a request with target T and no Route values
- **THEN** the destination SHALL be derived from T and the route set SHALL remain empty

### Requirement: Selected URI host and port

The destination derived from a SIP or SIPS URI SHALL use that URI's nonempty `maddr` as the host when present, and its URI host otherwise, following RFC 3261 §19.1.1 and RFC 3263 §4. The selected URI's explicit port SHALL be retained and an omitted port SHALL be returned as unspecified, represented by 0.

#### Scenario: Use the selected URI's routing parameters
- **GIVEN** a SIP request whose first Route is `<sip:proxy.example:5071;lr;maddr=relay.example>`
- **WHEN** the caller inspects the destination
- **THEN** the destination SHALL have host `relay.example` and port 5071

#### Scenario: Resolve an omitted port later
- **WHEN** the caller derives the destination of `<sip:next.example>`
- **THEN** the destination SHALL have host `next.example` and port 0

### Requirement: SIP URI transport preference

In the absence of a SIPS override, the destination SHALL carry the selected SIP URI's recognized transport preference and its transport property flags. Recognition of UDP and TCP SHALL be case-insensitive. An omitted or unrecognized transport SHALL leave the preference unspecified. A separate SIP Request-URI SHALL NOT contribute its transport preference when a Route supplies the destination.

#### Scenario: Select a Route transport
- **GIVEN** a SIP Request-URI containing `transport=udp` and loose Route `<sip:proxy.example;lr;transport=TcP>`
- **WHEN** the caller inspects the destination
- **THEN** the destination SHALL prefer TCP and mark it reliable

#### Scenario: Transport remains unresolved
- **WHEN** the caller derives destinations for `sip:192.0.2.1:5071` and `sip:192.0.2.1:5071;transport=unknown` separately
- **THEN** each SHALL have an unspecified transport preference

#### Scenario: Route without a transport
- **GIVEN** a SIP Request-URI with an explicit TCP preference and a first SIP Route without a transport parameter
- **WHEN** the caller inspects the destination
- **THEN** the destination SHALL have an unspecified transport preference

### Requirement: Transport preference for an IPv6 literal

In the IPv6-enabled profile, a UDP, TCP or TLS preference for a selected IPv6 literal SHALL use the corresponding IPv6 transport variant.

#### Scenario: Inspect a TCP target on IPv6
- **WHEN** the caller derives the destination of `sip:[2001:db8::1];transport=tcp`
- **THEN** the transport preference SHALL identify TCP over IPv6

### Requirement: SIPS security preference

In the TLS-enabled profile, a selected SIPS URI SHALL have a TLS preference, including when its URI transport parameter specifies TCP. With automatic TLS switching enabled, as it is by default, a SIPS original Request-URI SHALL also cause TLS selection through a SIP Route. With automatic switching disabled, a selected SIP Route SHALL use its own transport preference. The calculation describes the helper result. RFC 5630 §5.1.1 governs the UAC's wire behavior.

#### Scenario: Explicit TCP in a SIPS target
- **WHEN** the caller derives the destination of `sips:next.example;transport=tcp` in the TLS-enabled profile
- **THEN** the preference SHALL be TLS

#### Scenario: Use original target security in strict preparation
- **GIVEN** a SIPS Request-URI, a first strict SIP Route with TCP preference, and automatic TLS switching enabled
- **WHEN** the caller prepares the request route set
- **THEN** the calculated destination SHALL prefer TLS based on the original Request-URI

#### Scenario: Disable automatic switching
- **GIVEN** a SIPS Request-URI, a first loose SIP Route with no transport preference, and automatic TLS switching disabled
- **WHEN** the caller inspects the destination
- **THEN** the destination SHALL have an unspecified transport preference

### Requirement: No-route request preparation

Preparing a request with a SIP or SIPS target and no Route values SHALL use the Request-URI for next-hop selection and leave the routing values unchanged.

#### Scenario: Prepare a direct SIP request
- **WHEN** the caller prepares a request with SIP target T and no Route values
- **THEN** the next hop SHALL be derived from T without changing T or adding a Route

### Requirement: Loose request preparation

When the first Route has the `lr` URI parameter, route preparation SHALL select its URI as the next hop and preserve both the Request-URI and the ordered Route values, as in RFC 3261 §12.2.1.1. A Route field parameter outside the URI SHALL NOT establish loose routing.

#### Scenario: Prepare a loose route set
- **GIVEN** a request with target T and ordered Route values L and R, with L containing the `lr` URI parameter
- **WHEN** the caller prepares the route set
- **THEN** the next hop SHALL be derived from L, the Request-URI SHALL remain T, and the Route values SHALL remain L and R in order

#### Scenario: Field parameter without URI parameter
- **GIVEN** a first Route of `<sip:proxy.example>;lr` and a SIP Request-URI
- **WHEN** the caller prepares the route set
- **THEN** `sip:proxy.example` SHALL be promoted to the Request-URI by strict processing

### Requirement: Strict request preparation

With a strict first Route, preparation SHALL derive the next hop from its URI, promote that URI to the Request-URI, remove that Route value, and append the previous Request-URI after the remaining Route values. The relative order of the remaining Route values SHALL be preserved. RFC 3261 §§8.1.2 and 12.2.1.1 define the ordinary strict-routing procedure.

#### Scenario: Prepare a strict route set with later routes
- **GIVEN** target T and ordered Route values S, L1 and L2, with S strict
- **WHEN** the caller prepares the route set
- **THEN** the next hop SHALL be derived from S, the Request-URI SHALL be the URI from S, and the Route values SHALL be L1, L2 and T in order

#### Scenario: Distinct equal URI values
- **GIVEN** a strict first Route with a separately parsed URI textually equal to the Request-URI
- **WHEN** the caller prepares the route set
- **THEN** the first Route SHALL still be removed and the preceding Request-URI SHALL still be appended to the Route set

### Requirement: Hidden local Route selection

In the local hidden-Route extension profile, a first Route whose URI carries `hide` SHALL serve as a loose next hop even without `lr`. The library SHALL recognize `hide` case-insensitively and omit the hidden Route from the serialized request while retaining it for local route selection.

#### Scenario: Prepare and serialize with a hidden Route
- **GIVEN** a request with target T and first Route `<sip:hidden.example:5071;HiDe>`
- **WHEN** the caller prepares and serializes the request
- **THEN** the next hop SHALL be `hidden.example` on port 5071, and the in-memory Request-URI and Route values SHALL remain unchanged
- **AND** the serialized request SHALL omit the hidden Route

### Requirement: Repeat strict preparation

When the caller prepares an already prepared strict request with its routing values intact, the operation SHALL return the original strict next hop and leave the same prepared Request-URI and ordered Route values.

#### Scenario: Repeat an unchanged strict preparation
- **GIVEN** a request already prepared from target T and ordered Route values S and L, with S strict
- **WHEN** the caller prepares it again
- **THEN** the next hop SHALL still be derived from S, the Request-URI SHALL still be the URI from S, and the Route values SHALL remain L and T in order

#### Scenario: Inspect a strict request after preparation
- **GIVEN** the same prepared request with current Route values L and T
- **WHEN** the caller uses read-only destination inspection
- **THEN** inspection SHALL derive the next hop from the URI from L

### Requirement: Restore strict request routing values

When an intact strict rewrite is undone, the request SHALL recover the original Request-URI and ordered Route values, including the original first Route's field parameters. An undo attempt with no strict rewrite to restore SHALL have no effect.

#### Scenario: Restore after a strict rewrite
- **GIVEN** a request originally targeted at T with Route values S and L, where S is strict and has a field extension parameter
- **WHEN** the caller prepares and then restores the request
- **THEN** the Request-URI SHALL again be T and the ordered Route values SHALL again be S and L with the extension parameter on S

#### Scenario: Restore twice
- **GIVEN** a request whose strict rewrite has already been restored
- **WHEN** the caller restores it again
- **THEN** the Request-URI and Route set SHALL remain unchanged

### Requirement: Unsupported request routing input

Request destination inspection and preparation SHALL report an invalid-route error for a first Route whose URI scheme is neither SIP nor SIPS, even when a later Route is usable. A TEL Request-URI SHALL produce a missing-route-set error with no Route values and SHALL use a first loose SIP Route when one is present. The invalid-route and missing-route-set errors SHALL preserve the routing values.

#### Scenario: Unsupported first Route
- **GIVEN** a SIP request whose first Route uses a TEL URI and whose second Route uses a SIP URI
- **WHEN** the caller prepares or inspects the request
- **THEN** the operation SHALL report an invalid-route error and leave the Request-URI and Route values unchanged

#### Scenario: TEL target without a Route
- **WHEN** the caller prepares or inspects a request with a TEL Request-URI and no Route values
- **THEN** the operation SHALL report a missing-route-set error and leave the routing values unchanged

#### Scenario: TEL target through a loose SIP Route
- **WHEN** the caller prepares a request with a TEL Request-URI and loose SIP first Route
- **THEN** the destination SHALL be derived from the SIP Route and the Request-URI SHALL remain TEL

### Requirement: Selected transport during request preparation

Read-only request inspection SHALL report the URI-derived preference independently of an attached live transport. During preparation, an attached in-memory datagram transport SHALL be selected when the URI preference is unspecified. Loose preparation SHALL report an unsuitable-transport error when that attachment is used with a required TCP preference.

#### Scenario: Attach a datagram transport when the URI has no preference
- **GIVEN** a locally attached in-memory datagram transport and a SIP target without a transport preference
- **WHEN** the caller inspects the destination and then prepares the request
- **THEN** inspection SHALL report an unspecified preference and preparation SHALL select the attached transport's type

#### Scenario: Attach a datagram transport to a TCP route
- **GIVEN** a locally attached in-memory datagram transport and a first loose SIP Route with TCP preference
- **WHEN** the caller prepares the request
- **THEN** preparation SHALL report an unsuitable-transport error

### Requirement: Request destination host lifetime

The host text returned by direct URI destination calculation SHALL remain valid in the caller's result scope independently of the input URI. The host text produced by request inspection or preparation SHALL remain valid within its transmit object's allocation scope. Callers SHALL serialize access to a shared request during mutation and operations allocating in its shared result scope.

#### Scenario: Release the URI after calculating the destination
- **GIVEN** separate allocation scopes for a SIP URI and the direct calculation result
- **WHEN** the caller calculates the destination and releases the URI scope
- **THEN** the result host SHALL remain readable while its result scope is valid

#### Scenario: Use the request result in its transmit scope
- **WHEN** the caller reads the host returned by request destination inspection while the transmit allocation scope remains valid
- **THEN** the host text SHALL remain available

### Requirement: Built-in resolver transport defaults

For built-in resolution of a public SIP destination, an unspecified transport with neutral flags SHALL use UDP. An unspecified transport with a secure flag SHALL use TLS in the TLS-enabled profile, and one with a reliable flag alone SHALL use TCP. When the port is unspecified and no SRV port applies, the resulting UDP and TCP port SHALL be 5060 and the TLS port SHALL be 5061.

#### Scenario: Resolve default, reliable and secure literal transports
- **WHEN** separate resolutions of the same IPv4 literal omit transport and port and supply neutral flags, reliable alone, and secure alone in a TLS-enabled profile
- **THEN** the resulting type and port SHALL be UDP 5060, TCP 5060 and TLS 5061, respectively

### Requirement: Built-in literal location

The built-in SIP resolver SHALL return one address for an IP literal, without DNS queries, preserving any explicit port. The entry SHALL provide the literal as its name, its numeric socket address and address length, the transport variant matching the address family, and zero priority and weight.

#### Scenario: Resolve a literal while DNS is configured
- **GIVEN** an IPv6-enabled endpoint with built-in DNS configured
- **WHEN** the caller resolves `2001:db8::2` with TCP and explicit port 5071
- **THEN** it SHALL receive one entry named `2001:db8::2` with the IPv6 socket address, IPv6 address length, TCP over IPv6, port 5071 and zero priority and weight
- **AND** the DNS server SHALL receive no lookup for the request

### Requirement: Explicit-port hostname location

With built-in DNS configured and an explicit port on a hostname, the resolver SHALL query addresses for that hostname directly and SHALL skip NAPTR and SRV, consistent with RFC 3263 §§4.1–4.2. Each returned entry SHALL retain the hostname and requested port, use the transport variant matching its address family, and have zero priority and weight.

#### Scenario: Explicit default port still bypasses service discovery
- **GIVEN** a configured IPv6-enabled resolver and A and AAAA answers for `next.example`
- **WHEN** the caller resolves `next.example` with TCP and explicit port 5060
- **THEN** the service SHALL query the hostname's A and AAAA records without NAPTR or SRV
- **AND** the entries SHALL carry `next.example`, port 5060, TCP over their respective families, and zero priority and weight

### Requirement: Configured DNS address family and errors

During configured DNS address lookup in the IPv6-enabled profile, default and ordinary UDP, TCP and TLS transports SHALL use A and AAAA, while an explicitly IPv6 transport variant SHALL use AAAA only. Results from one family SHALL suffice for success. When every queried family returns NXDOMAIN, address lookup SHALL fail with a DNS name error and no address list.

#### Scenario: IPv6-specific hostname query
- **WHEN** the caller resolves a hostname with explicit port and TCP over IPv6
- **THEN** the resolver SHALL issue only an AAAA query and SHALL return the available IPv6 result with TCP over IPv6

#### Scenario: One family has usable addresses
- **GIVEN** an explicit-port hostname with two usable A records and no usable AAAA records
- **WHEN** the caller resolves it with ordinary TCP in the IPv6-enabled profile
- **THEN** the resolution SHALL succeed and include both IPv4 endpoints

#### Scenario: No family recognizes the name
- **WHEN** all configured DNS address queries for an explicit-port hostname return NXDOMAIN
- **THEN** resolution SHALL report a DNS name error and no address list

### Requirement: Transport-specific SRV service selection

With built-in DNS configured and no port on a hostname, the resolver SHALL first query the single SRV owner for the selected transport. It SHALL use `_sip._udp` for UDP, `_sip._tcp` for TCP, and `_sips._tcp` for TLS, including their IPv6 variants. This profile SHALL omit NAPTR. RFC 3263 §§4.1–4.2 define the SIP service labels and the distinct NAPTR procedure.

#### Scenario: Select the service owner before address lookup
- **WHEN** the caller requests an omitted-port location for `next.example` with default neutral transport, explicit TCP over IPv6, and a secure preference in separate lookups
- **THEN** the first queries SHALL be for SRV at `_sip._udp.next.example`, `_sip._tcp.next.example` and `_sips._tcp.next.example`, respectively
- **AND** none of the lookups SHALL issue a NAPTR query

### Requirement: SRV endpoint result metadata

For a successful ordinary SRV answer without Additional addresses, the resolver SHALL obtain addresses for the SRV target names using the configured DNS address family policy. A usable target address SHALL be returned with its SRV target name, port, priority, weight and the selected transport's variant matching the address.

#### Scenario: Resolve an advertised IPv6 target
- **GIVEN** a TCP-over-IPv6 service with SRV target `edge.example`, port 5071, priority 10 and weight 8, and no Additional addresses
- **WHEN** the resolver gets an IPv6 address for the target
- **THEN** it SHALL have queried target AAAA without A
- **AND** the returned entry SHALL include the address with TCP over IPv6, name `edge.example`, port 5071, priority 10 and weight 8

### Requirement: SRV result priority and multiplicity

With failure marking inactive, the SIP location result SHALL retain multiple usable ordinary SRV targets within result capacity, including those with equal priority. Entries for lower numeric priority SHALL precede higher numeric priority. Equal-priority ordering MAY vary.

#### Scenario: Two equally preferred servers remain available
- **GIVEN** an SRV response with two usable priority-10 targets and one usable priority-30 target within result capacity
- **WHEN** built-in SIP location resolves the targets
- **THEN** both priority-10 targets SHALL precede the priority-30 target and either order of the two priority-10 targets SHALL be valid

### Requirement: Original-host fallback after unavailable SRV data

When the initial SRV lookup returns NXDOMAIN, a successful answer with no records, or times out after the configured retries, configured DNS location SHALL query addresses for the original hostname using the selected transport's address family policy and default port. Successful fallback entries SHALL carry the original hostname and zero priority and weight.

#### Scenario: Service owner is absent
- **GIVEN** an omitted-port TCP-over-IPv6 destination whose SRV lookup returns NXDOMAIN and whose original hostname has an AAAA address
- **WHEN** the resolver falls back
- **THEN** it SHALL query the original hostname's AAAA record without A and report its IPv6 address on port 5060 with zero priority and weight

#### Scenario: Service lookup yields an empty answer or exhausts retries
- **WHEN** separate omitted-port TLS location attempts receive an empty successful SRV answer and exhaust the configured SRV retries, respectively
- **THEN** each attempt SHALL try address lookup for the original hostname using TLS default port 5061

### Requirement: Unresolved advertised SRV targets

After a positive ordinary SRV answer, the resolver SHALL omit unresolved targets when another advertised target yields an address. If every advertised target's address lookups report NXDOMAIN, the resolver SHALL report a DNS name error without an address list and SHALL skip original-host fallback.

#### Scenario: One advertised target resolves
- **GIVEN** an SRV answer with two ordinary targets and NXDOMAIN for the first target's address lookups
- **WHEN** the second target yields a usable address
- **THEN** location SHALL succeed using the second target and SHALL omit the first target

#### Scenario: No advertised target resolves
- **GIVEN** a positive SRV answer whose ordinary target names are all distinct from the original hostname
- **WHEN** every address query for each target returns NXDOMAIN
- **THEN** location SHALL report a DNS name error with no address list and SHALL skip the separate fallback to the original hostname

### Requirement: Location without configured DNS

With neither an application resolver nor a configured built-in DNS resolver, location of a hostname SHALL use the platform's address lookup without SIP SRV discovery. The resulting addresses SHALL use the explicit or default port and the appropriate transport family variant. An explicitly IPv6 type SHALL use only IPv6 addresses.

#### Scenario: Locate localhost without configured DNS
- **GIVEN** an IPv6-enabled host that resolves `localhost` to an IPv6 loopback address, and no resolver configured on the SIP endpoint
- **WHEN** the caller locates `localhost` with TCP over IPv6 and port 5071
- **THEN** the result SHALL contain the IPv6 loopback endpoint with port 5071 and TCP over IPv6

### Requirement: Built-in resolution completion

The built-in resolver SHALL complete each request once with its supplied token, a status and the address list on success. A literal or successful local system lookup SHALL complete before submission returns. The caller SHALL be able to consume the result during completion and SHALL keep the endpoint, token and caller-provided storage valid through completion.

#### Scenario: Observe inline completion for a literal
- **WHEN** the caller submits a numeric location with a unique token
- **THEN** completion SHALL run once before submission returns, receive the same token, and expose its address record

#### Scenario: Drive a cold DNS lookup to completion
- **GIVEN** a configured endpoint and a hostname with no cached answer
- **WHEN** the caller submits a location and processes endpoint events through the controlled DNS answer
- **THEN** completion SHALL report the answer and original token exactly once

### Requirement: Fully cached location completion

When all records for an otherwise successful address-only or SRV location are already cached and usable, the built-in resolver SHALL complete before submission returns without sending a new DNS question.

#### Scenario: Repeat a successful cached DNS location
- **GIVEN** all usable records from a successful configured DNS location remain cached
- **WHEN** the caller repeats the request without expiring those records
- **THEN** completion SHALL run inline and the DNS server SHALL receive no new question for that lookup

### Requirement: Application resolver substitution

An initialized endpoint with an installed application resolver SHALL delegate name and literal destinations to that resolver, including the requested host, port and transport preference. The application resolver MAY complete synchronously. Its completion SHALL convey the chosen status and any result entries to the original caller using the caller's token. The provider SHALL preserve the opaque token supplied for its completion.

#### Scenario: Resolve a literal using an installed provider
- **GIVEN** an installed provider that is invoked with a TCP literal and port 5070 and completes inline with a TCP endpoint on port 5081, priority 4 and weight 8
- **WHEN** the caller submits the location
- **THEN** the provider SHALL receive the original literal, port 5070 and TCP preference
- **AND** completion SHALL run inline and expose the provider's endpoint, priority and weight with the original caller token

#### Scenario: Provider reports no result for a name
- **GIVEN** an installed provider that completes a named lookup with an error and no records
- **WHEN** the caller submits a named TCP destination
- **THEN** the provider SHALL be invoked and the caller SHALL receive the provider status, no address list, and its original token

### Requirement: Application resolver reset

Removing an installed application resolver with no resolution pending SHALL restore built-in location for subsequent requests.

#### Scenario: Locate a literal after provider removal
- **GIVEN** a previously installed provider, removed while no lookups are pending
- **WHEN** the caller locates a numeric TCP destination at port 5070
- **THEN** the built-in resolver SHALL complete with the numeric TCP endpoint on port 5070 without invoking the removed provider

### Requirement: Received peer address on the top Via

On receipt of a valid request over UDP IPv4, UDP IPv6 or IPv4 TCP, the top Via SHALL expose the actual peer IP as `received`, including for a matching numeric sent-by with absent `rport`. The mandatory protocol cases are described by RFC 3261 §18.2.1 and RFC 3581 §4. Lower Via values SHALL remain unchanged by the annotation.

#### Scenario: Receive with matching numeric sent-by
- **GIVEN** an ordinary IPv4 UDP request whose top Via sent-by host matches the source IP and has no `rport`, and which has an additional Via
- **WHEN** the endpoint receives the request
- **THEN** the top Via SHALL expose the source IP as `received` and the additional Via SHALL remain unchanged

### Requirement: Populate requested Via response port

On receipt over UDP IPv4, UDP IPv6 or IPv4 TCP, a bare top Via `rport` SHALL be filled with the actual peer port as described in RFC 3581 §4. An absent top Via `rport` SHALL remain absent.

#### Scenario: Receive a TCP request with bare rport
- **GIVEN** a valid TCP request whose top Via has a bare `rport`, with the advertised port different from the connection peer port
- **WHEN** the endpoint receives the request
- **THEN** its exposed top Via `rport` SHALL equal the connection peer port

#### Scenario: Receive a UDP request without rport
- **WHEN** the endpoint receives a valid UDP request without a top Via `rport`
- **THEN** its exposed top Via `rport` SHALL remain absent

### Requirement: Immediate TCP response destination

For a valid request received over an open IPv4 TCP connection, response destination calculation SHALL return success and identify that connection, the actual peer socket address and its address length as the immediate candidate. This result SHALL take precedence over top Via `maddr` and `rport`, consistent with the reliable transport precedence in RFC 3261 §18.2.2.

#### Scenario: Reliable response route with maddr and rport
- **GIVEN** a valid request received on an open IPv4 TCP connection with both `maddr` and populated `rport` in the top Via
- **WHEN** the caller calculates the response destination
- **THEN** the result SHALL identify the incoming connection and actual peer socket address and length as the immediate candidate

### Requirement: UDP maddr response destination

For a valid IPv4 UDP request with a top Via `maddr`, response destination calculation SHALL use `maddr` as the host candidate without returning an immediate candidate, including when `rport` is present. This precedence follows RFC 3261 §18.2.2 and RFC 3581 §4.

#### Scenario: Via maddr and populated rport
- **GIVEN** an IPv4 UDP request whose top Via advertises port 5071 and includes `maddr=239.1.2.3` and a populated `rport`
- **WHEN** the caller calculates the response destination
- **THEN** the result SHALL have no immediate candidate and SHALL expose host `239.1.2.3` and port 5071

### Requirement: UDP response destination with rport

For a valid UDP receive context with a bare or populated top Via `rport` and no `maddr`, response destination calculation SHALL return the actual packet peer socket address and length and the incoming UDP transport as the immediate candidate. The host candidate SHALL be calculated independently.

#### Scenario: Peer port differs from the advertised port
- **GIVEN** an IPv6 UDP request with top Via `rport` populated from the peer port 5081 and sent-by port 5071
- **WHEN** the caller calculates the response destination
- **THEN** the immediate route SHALL use the receiving transport and actual peer socket address and length with port 5081
- **AND** the host candidate SHALL use the peer IP with port 5071

#### Scenario: Prepared descriptor carries a different Via port
- **GIVEN** a prepared IPv4 UDP receive descriptor with no `maddr`, no `received`, a populated `rport` of 5071, and actual peer port 5081
- **WHEN** the caller calculates the response destination
- **THEN** the immediate candidate SHALL use the peer socket address with port 5081 and the incoming transport
- **AND** the host candidate SHALL keep the sent-by host

### Requirement: UDP response destination without rport

For a valid UDP receive context whose top Via omits both `maddr` and `rport`, response destination calculation SHALL return only the host route.

#### Scenario: No symmetric routing request
- **GIVEN** an ordinary UDP request whose top Via lacks `maddr` and `rport`, with an advertised port differing from the peer port
- **WHEN** the caller calculates the response destination
- **THEN** the result SHALL have no immediate candidate and SHALL retain the advertised port in the host candidate

### Requirement: Response host candidate fields

For the supported UDP and IPv4 TCP branches, the host candidate SHALL use the advertised sent-by port or 5060 when omitted, and the incoming transport type, family and corresponding property flags. Unless IPv4 UDP `maddr` selected the host, the host candidate SHALL use `received` when available. In a prepared IPv4 UDP descriptor without `maddr` or `received`, it SHALL use the sent-by host.

#### Scenario: Host candidate alongside an immediate TCP route
- **GIVEN** an IPv4 TCP request whose top Via uses a named sent-by with no port and has a populated `received`
- **WHEN** the caller calculates the response destination
- **THEN** the host candidate SHALL use the `received` IP, port 5060 and the reliable IPv4 TCP type and flags

#### Scenario: Prepared UDP receive context without received
- **GIVEN** a prepared IPv4 UDP descriptor whose top Via has sent-by `sender.example:5071` and omits `received`, `maddr` and `rport`
- **WHEN** the caller calculates the response destination
- **THEN** the host candidate SHALL be `sender.example` on port 5071 using the datagram IPv4 UDP type and flags

### Requirement: Response destination result ownership

Response destination calculation SHALL return host text in the caller's result allocation scope and any immediate transport as a borrowed reference with no additional reference acquired for the caller. Calculation SHALL preserve the input Via `received` and `rport` values.

#### Scenario: Read the candidate without acquiring a transport reference
- **GIVEN** a valid receive descriptor and a separate caller result scope
- **WHEN** the caller calculates and reads an immediate candidate and its host candidate
- **THEN** the immediate candidate SHALL identify the same transport without increasing its reference count
- **AND** the host text SHALL remain valid within the result scope
- **AND** the input Via's `received` and `rport` SHALL retain their preceding values
