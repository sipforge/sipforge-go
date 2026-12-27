## Purpose

Define the SIP registration client's request preparation, transaction sequencing, operation results and local lifecycle.

## ADDED Requirements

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
