# sip-registration Specification

## Purpose
Define the SIP registration client's request preparation, transaction sequencing, operation results and local lifecycle.

## Requirements

### Requirement: REGISTER addressing and owned configuration

A registration client SHALL own its registrar URI, From identity, To address of record and configured bindings. It SHALL reject invalid ordinary URI inputs. Preparation SHALL use a SIP or SIPS registrar domain without user information, a tagged From and untagged To, REGISTER in the start line and CSeq, and no body.

#### Scenario: Prepare distinct request identities after source reuse

- **WHEN** a caller reuses the storage of a configured registrar, From, To and Contact and prepares a request
- **THEN** the request SHALL contain the configured values, a From tag and an untagged To

### Requirement: Registration Contact scheme validation

An ordinary SIPS registration binding SHALL use a SIPS registrar, SIPS From and To, and a Contact set consisting entirely of SIPS URIs. The client SHALL validate the actual Contact set before routing and after transmit hooks. SIP registrations MAY carry SIP and other ordinary Contact forms.

#### Scenario: Check Contact scheme after transmit edits

- **WHEN** a caller or transmit handler introduces a SIPS binding into a SIP registration Contact set
- **THEN** the client SHALL refuse to transmit that request

### Requirement: Independent REGISTER request preparation

Preparation SHALL return an owned send reference and emit neither traffic nor callbacks. It SHALL preserve the configured order of Contacts and their parameters, Routes and additional headers. Clearing Routes SHALL leave additional fields in place. A prepared copy SHALL remain readable after later configuration changes and local destruction.

#### Scenario: Keep a prepared request after configuration changes

- **WHEN** the caller changes Contacts, clears Routes, and then destroys an idle client
- **THEN** the earlier prepared request SHALL retain its original headers and requested expiration

### Requirement: Registration expiry and binding updates

An explicit default duration SHALL produce Expires and an absent duration SHALL omit it. Per-Contact expires SHALL take precedence. Replacing bindings SHALL prepare active entries in the new order and include effective zero expiry for each omitted prior binding. A client with no bindings and no requested duration SHALL support a Contact-free query.

#### Scenario: Replace B and C for A and B

- **WHEN** a caller replaces Contacts A and B with B and C
- **THEN** the prepared update SHALL carry B and C in order and include A with effective expiry zero

#### Scenario: Query current bindings

- **WHEN** a client with no Contacts and no requested expiration prepares a query
- **THEN** the request SHALL omit Contact and Expires

### Requirement: Registration removal confirmation

The client SHALL compare binding identities as serialized for REGISTER. A pending removal generation SHALL be confirmed only when its matching 2xx acknowledges an attempt that carried that effective-zero removal.

#### Scenario: A successful response leaves excluded removals pending

- **WHEN** a transmit handler omits a pending removal and the registrar returns 2xx to that attempt
- **THEN** the client SHALL retain the removal for subsequent updates

### Requirement: Explicit binding removal

Targeted removal SHALL prepare the configured Contacts with effective expiry zero regardless of prior per-Contact values. Removal of all bindings SHALL transmit a single wildcard Contact and Expires zero for SIP and SIPS registrar URIs.

#### Scenario: Prepare targeted and wildcard removals

- **WHEN** the caller prepares both forms of removal for configured positive bindings
- **THEN** the targeted form SHALL make each selected duration zero and the wildcard form SHALL carry only the wildcard with Expires zero

### Requirement: REGISTER sequence and transaction identity

The client SHALL keep one Call-ID for the registrar and increment CSeq once for each newly transmitted REGISTER. Preparation and reservation SHALL leave the next sequence unchanged. UDP retransmissions SHALL reuse the admitted transaction's CSeq and Via.

#### Scenario: Prepare independently then send consecutive transactions

- **WHEN** a client prepares several drafts then sends successive REGISTER requests with a retransmission between new transactions
- **THEN** each new wire request SHALL use the same Call-ID with the next CSeq and a fresh branch
- **AND** the retransmission SHALL use the original CSeq and branch

### Requirement: Registration operation admission and reservation

A client SHALL allow one admitted operation or one reservation. A busy rejection SHALL leave the submitted reference with the caller. Acceptance SHALL transfer one reference before inline callbacks. A reservation SHALL admit only its prepared draft, and an attempt to submit that draft SHALL end the reservation. An independently retained reference SHALL remain separate.

#### Scenario: Reserve and send one prepared draft

- **WHEN** a caller reserves a draft, attempts to send a competing draft and then sends the reserved one
- **THEN** the competing draft SHALL remain caller-owned and only the reserved request SHALL be eligible for transmission

### Requirement: REGISTER observation and completion

A completion SHALL identify the client and operation, expose the matching CSeq and local and SIP outcomes separately, and include the reason, response, returned Contacts, any interpreted expiry and whether it is explicit unregistration. Registered final observers SHALL run before retries or terminal completion. Provisional responses and explicit unregistration SHALL skip final observation.

#### Scenario: Observe Trying and the final independently

- **WHEN** a registrar sends a provisional 100 followed by 403
- **THEN** only 403 SHALL reach the final observer and terminal callback, in that order, with the received reason and request CSeq and local success

#### Scenario: Complete explicit unregistration

- **WHEN** a registrar responds to a targeted removal
- **THEN** only the terminal callback SHALL report the final result with unregistration indicated

### Requirement: REGISTER timeouts and inline resolution outcomes

A transaction timeout SHALL complete with SIP code 408, local success and no response. A received 408 SHALL retain its received response. A resolver failure after operation admission SHALL complete with a local error and code 503. When resolution fails immediately, the accepted local result and applicable callbacks SHALL be available before submission returns.

#### Scenario: Distinguish local timeout, received timeout and resolver rejection

- **WHEN** a registrar is silent, replies with 408 or cannot be resolved respectively
- **THEN** the operation SHALL distinguish the two 408 outcomes by response presence and SHALL report the resolver cause with 503

### Requirement: REGISTER challenge and interval retries

An applicable 401 or 407 SHALL permit renewal with the matching credential. Missing credentials SHALL end the operation with the challenge code and a local error. A valid 423 above a positive requested duration SHALL permit a new request meeting Min-Expires for all positive bindings. A repeated equal minimum SHALL be terminal. New attempts SHALL preserve Call-ID and use successive CSeq and new Via branches.

#### Scenario: Correct increasing minimum durations

- **WHEN** a registrar returns increasing Min-Expires values in 423 responses
- **THEN** explicit positive Contact durations and the default duration SHALL meet each new minimum on the next attempt
- **AND** an equal minimum SHALL produce no new request

#### Scenario: Preserve the minimum across transmit edits and authentication

- **GIVEN** a registration operation has applied a registrar's Min-Expires
- **WHEN** a transmit handler sets a shorter positive expiry or leaves a binding's effective expiry unspecified on an interval correction or subsequent Digest renewal
- **THEN** the client SHALL refuse that wire attempt with a local error
- **AND** an explicit zero-expiry binding SHALL remain valid

### Requirement: Latest registration result and local destruction

A new reservation or transmission SHALL supersede an earlier result for conditional destruction. An idle client with the current result can be destroyed locally. Nonforced destruction while a send is pending SHALL refuse. Forced destruction SHALL suppress remaining callbacks. Destroying a client SHALL emit no request and keep any accepted operation's resources valid through cleanup.

#### Scenario: Compare a reserved draft to an older result

- **WHEN** a client reserves a new draft after a completed operation
- **THEN** the earlier result CSeq SHALL be unavailable for conditional destruction, and a later current completed result can authorize idle destruction

### Requirement: Reserved request after registration destruction

A destroyed client SHALL reject a reserved positive registration without sending. The same reserved explicit Expires-zero unregistration SHALL remain eligible once. Neither path SHALL invoke registration callbacks.

#### Scenario: Submit outstanding reservations after destruction

- **WHEN** destroyed clients submit their previously reserved positive and zero-expiry requests
- **THEN** only the zero-expiry request SHALL reach the registrar, with both callback paths suppressed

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

### Requirement: Public Go registration client

The Go registration package SHALL own the REGISTER client, its binding state, retry and renewal policy, and operation callbacks. Endpoint services SHALL continue to own transaction admission, timers and transport lifetime.

#### Scenario: Register through the public package

- **WHEN** a caller constructs a registration client for an existing endpoint and sends a prepared REGISTER
- **THEN** the client SHALL observe and complete the same operation through the existing endpoint and SHALL preserve the accepted transport, credential retry and renewal behavior
