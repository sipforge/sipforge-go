## ADDED Requirements

### Requirement: Matched registration binding results

A received success SHALL preserve all returned Contacts and expose matching binding results separately. Matching SHALL use the actual attempted REGISTER Contact URIs and protocol URI equivalence or the enabled marker profile. The returned Contact expiry SHALL take precedence over response Expires. Positive confirmation SHALL require an actual matched duration.

#### Scenario: Confirm matched values with both expiry sources

- **GIVEN** two own bindings and a response with explicit expirations of 28 and 2 for an own and an unrelated binding respectively, and response Expires 8
- **WHEN** the other own binding is returned without a Contact expires value
- **THEN** the result SHALL expose all three response Contacts and report grants of 28 and 8 for the matching bindings

#### Scenario: Keep absent and removed bindings apart from grants

- **WHEN** a success omits matching Contact values, supplies no expiry for the matching binding, or returns zero for that binding with positive response Expires
- **THEN** the client SHALL record no positive grant for the affected binding

#### Scenario: Preserve an ambiguous Contact expiry without confirming it

- **WHEN** a single returned Contact contains multiple expiry parameters
- **THEN** the result SHALL expose the Contact and leave its grant absent, even with a response Expires value

### Requirement: Scalar registration grant

The completion result and client info SHALL expose the shortest positive confirmed duration for a successful update. A successful explicit removal SHALL expose a confirmed zero. The raw response Expires value SHALL remain accessible separately.

#### Scenario: Ignore shorter unrelated bindings

- **WHEN** two matching bindings have durations 30 and 19 and an unrelated binding has duration 2
- **THEN** the result and client info SHALL report a 19-second grant

### Requirement: Optional registration Contact marker

When the opt-in SIP/SIPS Contact marker profile is enabled, outgoing Contact URIs without `x-uid` SHALL receive a stable marker and outgoing supplied values SHALL survive preparation. A unique corresponding marker SHALL permit matching across a changed port on an otherwise equivalent URI. A marker SHALL NOT override port mismatch when the profile is disabled.

#### Scenario: Match the adjusted port only when enabled

- **WHEN** an otherwise matching Contact with a distinct retained marker is returned at a different port with expires 23 and response Expires 11
- **THEN** enabled matching SHALL recognise the explicit 23-second grant
- **AND** disabled matching SHALL report no grant for that port-mismatched binding

### Requirement: Registration refresh scheduling

An opted-in operation with confirmed positive bindings SHALL schedule one renewal before the shortest confirmed grant expires. A grouped renewal SHALL preserve Call-ID, the maintained Contacts and the configured requested expiration, and allocate the next CSeq. An ordinary accepted update without automatic refresh selected SHALL leave no renewal scheduled.

#### Scenario: Renew the group on the shortest grant

- **GIVEN** an opted-in update requests Expires 40 and receives confirmed durations of 28 and 8 with a lead of two seconds
- **WHEN** the deadline is reached
- **THEN** the group SHALL renew around six seconds after the success, with the original identity, maintained Contacts, Expires 40 and the next CSeq

#### Scenario: Keep the acknowledged requested interval after transmit edits

- **WHEN** a transmit handler changes the request-level expiry from zero to a positive interval on the acknowledged update
- **THEN** automatic renewal SHALL retain that acknowledged requested interval, separately from the grant returned by the registrar

#### Scenario: Disable the prior plan when an update is admitted

- **WHEN** a manual update without automatic refresh selected is accepted
- **THEN** the previous plan SHALL be canceled before waiting for a response
- **AND** a refused update SHALL preserve the previous plan

### Requirement: Registration refresh information

The client SHALL report whether automatic refresh is selected and whether a renewal is scheduled. A scheduled renewal SHALL expose the approximate time until due separately from the granted duration. The effective lead SHALL remain bounded by the positive expiry.

#### Scenario: Show ordinary and bounded renewal delays

- **WHEN** the grant and lead are 28 and 5, 8 and 5, 8 and 10, or 3 and 1 seconds
- **THEN** client info SHALL report an initial renewal delay of approximately 23, 5, 5, or 2 seconds respectively

### Requirement: Registration refresh cancellation

A successfully completed explicit deregistration SHALL cancel any pending automatic refresh. Local client destruction, cancellation of the originating caller context, or endpoint shutdown SHALL invalidate future refresh claims. A due refresh SHALL respect active operations and reservations.

#### Scenario: Remove bindings before renewal

- **GIVEN** an automatic refresh is scheduled
- **WHEN** explicit deregistration succeeds before the renewal deadline
- **THEN** its result SHALL report a confirmed interval of zero, and no registration from that schedule SHALL follow

### Requirement: Registration transport settings

An ordinary REGISTER with a selected live UDP transport SHALL use that transport and preserve configured Contact. A Via sent-by override SHALL be copied and apply only to its associated transport. Otherwise the top Via SHALL use the selected transport's published address.

#### Scenario: Switch sockets and clear the override

- **GIVEN** a Via sent-by override applies to UDP socket A
- **WHEN** the client sends using A, switches to B, then uses A again after clearing the override
- **THEN** the requests SHALL use those source sockets and their top Via SHALL expose the override, B's publication and A's publication in order

### Requirement: Registration transport snapshot

The last-transport report SHALL be absent before a received success. On success it SHALL identify the actual selected transport as value metadata. Explicit release SHALL clear the report and its registration-held reference.

#### Scenario: Inspect and release a successful send transport

- **WHEN** a successful operation reports its selected transport and the application explicitly releases the report
- **THEN** the first inspection SHALL identify that transport and the next SHALL report absence

### Requirement: Registration Service-Route exposure

The completion response SHALL retain received Service-Route fields in order. With no configured Route list, REGISTER SHALL remain free of Route fields learned from that response.

#### Scenario: Read a Service-Route without changing registration routing

- **WHEN** a received success provides Service-Route and another REGISTER is prepared without changing configuration
- **THEN** the completion response SHALL expose Service-Route and the later request SHALL omit the received route
