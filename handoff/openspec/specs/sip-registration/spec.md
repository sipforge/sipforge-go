# sip-registration Specification

## Purpose

Define the SIP registration client contract for preparing and submitting REGISTER requests, interpreting results and binding expirations, and managing refresh and client lifetime. REGISTER uses the non-INVITE transaction, SIP routing, and authentication contracts.

## Requirements

### Requirement: Registration initialization and identity

An initialized registration client SHALL prepare REGISTER for the configured registrar URI before route processing, using the configured From identity and To address of record. REGISTER SHALL appear in the request line and CSeq. A prepared ordinary request SHALL have a tagged From, an untagged To, and no body. The client SHALL retain its configuration independently of the caller's input storage.

#### Scenario: Prepare a request with distinct identities
- **GIVEN** a live endpoint and a registration client initialized with a registrar URI, distinct From and To addresses, and configured Contacts
- **WHEN** the caller reuses the input storage and prepares REGISTER
- **THEN** the prepared request SHALL contain the configured registrar URI, its respective From and To addresses, the configured Contacts, and the REGISTER method in both locations.

### Requirement: Registration URI errors

A fresh registration client's initialization SHALL reject an invalid ordinary URI in the registrar, From, To, or Contact input with an invalid-URI status.

#### Scenario: Reject each invalid URI
- **WHEN** the caller initializes separate fresh clients with one invalid URI in each of the four positions
- **THEN** each attempt SHALL report invalid URI.

### Requirement: REGISTER protocol addressing

Before route processing, a protocol-valid REGISTER SHALL use a SIP or SIPS registrar Request-URI without user information or its `@` separator. The To value SHALL identify the SIP or SIPS address of record under RFC 3261 §10.2. These wire preconditions apply independently of the initialization operation's error reporting.

#### Scenario: Address the registrar domain and the registered user
- **GIVEN** a client configured with registrar `sip:registrar.example` and address of record `sip:user@example`
- **WHEN** a new REGISTER is prepared for the ordinary protocol role
- **THEN** its original Request-URI SHALL identify the registrar domain without a user, and its To URI SHALL identify the configured address of record.

### Requirement: Prepared registration ownership

Successful preparation SHALL return one caller-owned transmit reference and SHALL emit no request or completion callback by itself. With the endpoint still live, the prepared request SHALL retain its fields after subsequent client configuration changes and quiescent destruction of the client.

#### Scenario: Inspect a prepared request after client destruction
- **GIVEN** a prepared REGISTER with Contact A and Expires 120 that has never been submitted
- **WHEN** the caller changes the client configuration and then destroys the idle client
- **THEN** the retained request SHALL still expose Contact A and Expires 120 until the caller releases it.

### Requirement: Registration wire sequencing

A registration client SHALL reuse its Call-ID and increment CSeq by one on successive new REGISTER transactions for the configured registrar under RFC 3261 §10.2. A normal retransmission SHALL retain the existing transaction identity. Preparing messages without submitting them SHALL leave the next wire sequence unadvanced. REGISTER SHALL remain outside a dialog.

#### Scenario: Distinguish preparation, submission, and retransmission
- **GIVEN** one client that has prepared multiple REGISTER requests without sending any
- **WHEN** the caller submits a REGISTER and later submits another after completion, with a transaction retransmission in the first exchange
- **THEN** the two new wire transactions SHALL have the same Call-ID and consecutive CSeq values
- **AND** the retransmission SHALL retain the first transaction's CSeq and Via branch.

### Requirement: Registration Contact and requested expiration

During ordinary preparation of active bindings, REGISTER SHALL preserve supplied Contact order and parameters, including q and per-Contact expires. A configured interval SHALL produce the message Expires field and an unspecified interval SHALL omit it. Removals and interval corrections apply their own expiry rules. Effective requested duration follows Contact expires, then message Expires, then the registrar default under RFC 3261 §10.3.

#### Scenario: Apply a changed default interval on preparation
- **GIVEN** ordered Contacts A and B, with Contact A specifying expires 30 and B omitting it
- **WHEN** the caller changes the requested interval to 120 and prepares REGISTER
- **THEN** A SHALL precede B, A SHALL still have expires 30, and the message SHALL carry Expires 120
- **AND** the requested durations for A and B SHALL be 30 and 120 respectively.

#### Scenario: Omit the overall interval
- **WHEN** the caller prepares a REGISTER with an unspecified requested interval and a Contact carrying expires 30
- **THEN** it SHALL omit the message Expires field and retain the Contact expires value.

### Requirement: Contact-free registration query

A client configured with an empty initial Contact list and unspecified expiration SHALL support a Contact-free REGISTER query under RFC 3261 §10.2.3. Sending that form queries the existing bindings for the address of record without requesting changes.

#### Scenario: Query the registrar's current bindings
- **WHEN** the caller prepares REGISTER with no configured Contacts and no requested expiration
- **THEN** the prepared message SHALL omit Contact and Expires.

### Requirement: Contact replacement with removals

Replacing a configured Contact list SHALL allow additions, retained bindings and removal of omitted bindings in the outbound update. The update SHALL include each unchanged binding once and represent each omitted prior binding with effective expiry zero.

#### Scenario: Retain one binding and replace another
- **GIVEN** configured distinct Contacts A and B
- **WHEN** the caller replaces the list with B then C and prepares the update
- **THEN** the request SHALL carry B then C as active entries and A as an entry with Contact expires zero.

#### Scenario: Remove an entire configured list through replacement
- **GIVEN** two configured ordinary Contacts
- **WHEN** the caller replaces the list with an empty list and prepares the update
- **THEN** it SHALL identify the two removed Contacts with effective expiry zero.

### Requirement: Targeted binding removal

The targeted unregistration operation SHALL prepare REGISTER for the client's configured bindings with effective expiry zero for each selected Contact under RFC 3261 §§10.2.2 and 10.3. A prior positive per-Contact expires SHALL NOT override the requested removal.

#### Scenario: Unregister contacts with mixed expiration settings
- **GIVEN** two selected Contacts, one with an explicit positive expires and one that inherits the message interval
- **WHEN** the caller prepares targeted removal
- **THEN** the request SHALL list the selected Contacts and the requested expiration of each SHALL be zero.

### Requirement: All-bindings removal

The all-bindings unregistration operation SHALL prepare the AOR-wide removal form of RFC 3261 §10.2.2, with a single wildcard Contact and message Expires zero.

#### Scenario: Prepare wildcard removal
- **GIVEN** a registration client configured for an address of record
- **WHEN** the caller prepares removal of all bindings
- **THEN** the prepared REGISTER SHALL target that address of record with exactly one Contact value of `*` and Expires 0.

### Requirement: Registration route and additional header configuration

A registration client SHALL apply its explicitly configured Route list in order on prepared requests, clear that list when supplied an empty list, and append configured additional headers in supplied order. The client SHALL retain those values independently of their input storage.

#### Scenario: Clear routes independently of additional headers
- **GIVEN** stored routes A and B and additional fields added in two calls
- **WHEN** the caller releases the input storage and prepares requests before and after clearing the Route list
- **THEN** the first request SHALL carry A then B and the second SHALL have no configured routes
- **AND** both SHALL carry the added fields in their supplied order.

### Requirement: Registration submission while busy

An ordinary accepted REGISTER submission SHALL report success and leave the client busy while the transaction is pending. A competing send on that client SHALL report registration busy without sending another request. Ordinary terminal completion SHALL make the client idle when nothing else is pending or reserved.

#### Scenario: Submit again before the final
- **GIVEN** a client with one pending REGISTER
- **WHEN** the caller submits a second request and then processes the first response
- **THEN** the second submission SHALL report busy and the registrar SHALL receive no second exchange
- **AND** the original operation SHALL complete and the client SHALL become idle.

### Requirement: Registration send reference ownership

The registration send operation SHALL consume the submitted transmit reference for an accepted ordinary send and for an ordinary send rejected as registration busy. An independently retained transmit reference SHALL remain available to the caller.

#### Scenario: Retain an accepted and a competing request
- **GIVEN** two prepared requests with their own independent caller reference in addition to the submitted reference
- **WHEN** the caller submits the first request, submits the second while the first is pending, and polls through the first transaction's cleanup
- **THEN** the client SHALL consume the submitted references on both paths and each independent caller reference SHALL remain readable.

### Requirement: Registration completion result

Operation completion SHALL identify the registration client and caller token, report the local status and SIP code separately, and expose any received response and its reason. When associated with a transmitted REGISTER it SHALL identify that request's CSeq. The callback SHALL expose the returned Contacts, interpreted expiration or its absence, and whether the operation was an unregistration.

#### Scenario: Observe registrar rejection despite local success
- **GIVEN** an ordinary sent REGISTER and an installed completion callback
- **WHEN** the registrar returns 403
- **THEN** the callback SHALL identify the client and token and SHALL report the received 403 with its reason and matching CSeq
- **AND** local success SHALL be distinct from the rejected registration outcome.

### Requirement: Registration final response observation

When installed, a registration transaction callback SHALL report ordinary received final responses before any automatic follow-up request and before the operation's terminal callback. Provisional 100 SHALL trigger neither callback. Explicit unregistration SHALL report its terminal result through the operation callback without invoking the transaction callback.

#### Scenario: Report a normal final after Trying
- **WHEN** the registrar responds to a registration with 100 and later with 200
- **THEN** no callback SHALL report the 100 and the callback for the transaction final SHALL precede the terminal callback for 200.

#### Scenario: Complete explicit unregistration
- **WHEN** an explicit unregistration receives an ordinary 200
- **THEN** the operation callback SHALL report the result as an unregistration and no registration transaction callback SHALL run.

### Requirement: Registration authentication retry

With matching configured credentials and ordinary synchronous Digest handling, a 401 or 407 SHALL continue registration using the matching authorization header under SIP authentication. Its new transaction SHALL retain Call-ID, advance CSeq by one, and use a fresh branch. Without a matching credential the client SHALL complete with the received challenge code and an unavailable-credential local error.

#### Scenario: Complete an authenticated registration
- **GIVEN** a registrar challenges the initial REGISTER with an ordinary 401 and the client has a matching credential
- **WHEN** the client processes the challenge and the registrar returns 200 to the authenticated retry
- **THEN** the new REGISTER SHALL carry Authorization and the successive registration identity
- **AND** the operation callback SHALL report the terminal 200.

#### Scenario: Fail a challenge without credentials
- **WHEN** the client processes a 401 with no matching credential
- **THEN** there SHALL be no authenticated retry and the operation callback SHALL report the received 401 and unavailable-credential error.

### Requirement: Registration interval correction

In the ordinary automatic correction profile, a valid 423 with Min-Expires greater than the current requested duration SHALL cause an interval-corrected REGISTER for the verified default-expiry case. A retry SHALL request at least the advertised minimum for every retried positive binding, including any binding with an explicit Contact expires, under RFC 3261 §10.2.8.

#### Scenario: Retry with progressively higher minimum intervals
- **GIVEN** a REGISTER with Expires 60 and no per-Contact override
- **WHEN** the registrar responds with 423 and Min-Expires 120 and responds to the retry with 423 and Min-Expires 180
- **THEN** the retries SHALL request 120 then 180 using the same Call-ID, consecutive new CSeq values and new Via branches
- **AND** each intermediate 423 SHALL be observable before the next retry, with one terminal result when the operation completes.

#### Scenario: Keep a retry consistent with an explicit Contact interval
- **GIVEN** a permitted interval-correction retry of a Contact previously requesting 30 seconds explicitly and a valid Min-Expires of 120
- **WHEN** the corrected request is sent
- **THEN** that Contact's effective requested duration SHALL be at least 120 seconds.

### Requirement: Interval correction without higher minimum

In the ordinary profile with a single current requested duration, a received 423 naming an equal minimum SHALL report a terminal 423 without another interval retry.

#### Scenario: Repeated minimum after correction
- **GIVEN** a request that was already corrected to request 120 seconds
- **WHEN** the same registrar returns another 423 with Min-Expires 120
- **THEN** the operation SHALL complete on that response without another corrective REGISTER.

### Requirement: Registration timeout without a response

A silent peer leading to ordinary registration transaction timeout SHALL produce a terminal local outcome with code 408 and no received response. A received 408 SHALL expose its response and reason. In these ordinary verified cases both outcomes SHALL report success in the callback's local status field. Local timeout SHALL emit no SIP 408 to the peer.

#### Scenario: Compare a silent peer with a received timeout response
- **WHEN** one REGISTER transaction expires in silence and another receives a final 408
- **THEN** both completions SHALL report local status success and SIP code 408
- **AND** only the second SHALL expose a received response and its reason.

### Requirement: Registration resolution failure

In the immediate failing resolver profile, submission SHALL report the resolution failure and the installed callbacks SHALL be able to run inline with a local 503 outcome, the error reason, and no received response.

#### Scenario: Reject the destination before transmission
- **GIVEN** a registration client with an application resolver that immediately returns a failure without a destination
- **WHEN** the caller submits REGISTER
- **THEN** submission SHALL return an error without transmitting REGISTER
- **AND** the callbacks SHALL report a local 503 without a received response before submission returns.

### Requirement: Registration request reservation

A successful reservation of a particular prepared REGISTER SHALL mark the client busy and reject other send attempts while reserved. The caller SHALL submit the reserved request to end the reservation. After submitting, the reservation SHALL end even if the submission fails. The accepted transaction may independently keep the client busy until completion.

#### Scenario: Hold one prepared request for submission
- **GIVEN** two prepared requests on one idle client
- **WHEN** the caller reserves one, attempts the other, and then submits the reserved request
- **THEN** the competing send SHALL report busy and only the reserved REGISTER SHALL reach the registrar.

#### Scenario: End the reservation after an immediate resolution failure
- **GIVEN** an idle client with a reserved REGISTER and an application resolver that immediately returns a failure
- **WHEN** submitting the reserved request fails before transmission
- **THEN** the reservation SHALL end and the client SHALL report idle when no other operation is pending.

### Requirement: Latest registration result

A newer reserved or transmitted REGISTER SHALL supersede an older result for the latest-CSeq check. Conditional destruction using that older CSeq SHALL refuse. Conditional destruction of an idle client with its current result CSeq SHALL succeed.

#### Scenario: Compare old and current result identities
- **GIVEN** a completed REGISTER with CSeq N
- **WHEN** a newer REGISTER is reserved and subsequently completes using CSeq N + 1
- **THEN** N SHALL cease being latest from reservation onward and conditional destruction using N SHALL refuse
- **AND** once idle, the latest check for N + 1 and conditional destruction with that value SHALL succeed.

### Requirement: Registration destruction during a pending send

Nonforced destruction of a client with a pending transaction SHALL report busy and leave the operation active. Forced destruction SHALL suppress both callbacks for the pending exchange. An independent caller hold SHALL preserve the pending-destroy handle through transaction completion until release. Destroying a client alone SHALL emit no unregistration.

#### Scenario: Hold a client through forced destruction
- **GIVEN** a pending REGISTER and an independent caller hold on the registration client
- **WHEN** nonforced destruction reports busy, then the caller forces destruction and polls through the final result
- **THEN** neither callback SHALL report that result
- **AND** the client SHALL remain held until the caller releases the hold and SHALL then report that it has been destroyed.

### Requirement: Reserved request after client destruction

For the verified destruction path with a prepared request already reserved, submitting a positive-expiry REGISTER SHALL report cancellation without transmission. Submitting a reserved Expires-zero unregistration SHALL remain possible. Neither path SHALL report a result through registration callbacks.

#### Scenario: Compare outstanding reservations during destruction
- **GIVEN** two independent clients whose reserved requests are positive registration and Expires-zero unregistration respectively
- **WHEN** each client is destroyed and its reserved request is then submitted
- **THEN** the positive registration SHALL be cancelled and only the unregistration SHALL reach the registrar
- **AND** neither client's registration callbacks SHALL run.

### Requirement: Matched response Contact expiration

A successful response SHALL expose its returned Contacts separately from confirmation of the client's bindings. For each matching binding, the client SHALL use its returned Contact expires first and response Expires when that parameter is absent. Matching SHALL follow SIP URI equivalence under RFC 3261 §§10.2.4 and 19.1.4 or the explicitly enabled marker option.

#### Scenario: Ignore a shorter unrelated binding
- **GIVEN** a 200 contains the client's matching Contact with expires 28, an unrelated Contact with expires 2, and Expires 8
- **WHEN** the client evaluates the response
- **THEN** both Contacts SHALL be observable in the result and the client's binding duration SHALL be 28.

#### Scenario: Apply each binding's own expiry source
- **GIVEN** two matching returned Contacts, one with expires 28 and one without a per-Contact expiry, and response Expires 8
- **WHEN** the client evaluates those bindings
- **THEN** their respective durations SHALL be 28 and 8.

### Requirement: Binding confirmation boundaries

A successful REGISTER result SHALL distinguish positive grants for the client's matching bindings from absent, unrelated, or explicitly zero-duration bindings. A response without a granted duration for a matching binding SHALL NOT present a requested value or local fallback interval as a confirmed grant.

#### Scenario: Process 200 without a positive matching binding
- **WHEN** separate 200 responses contain no Contact, only unrelated Contacts, or a matching Contact with expires 0 and positive response Expires
- **THEN** none SHALL establish a positive grant for the client's affected binding.

### Requirement: Scalar registration interval

In the measured positive matched profile, a public scalar interval SHALL reflect the shortest applicable positive duration when all matched Contacts carry explicit positive expirations. The ordinary single matching Contact with no expires and positive response Expires SHALL use that response interval. The result and public information SHALL agree after successful processing.

#### Scenario: Expose the shortest explicit grant
- **GIVEN** matching Contacts carrying expires 30 and expires 19 and another unrelated Contact with expires 2
- **WHEN** the client completes the successful registration
- **THEN** its result and public information SHALL expose 19 seconds as the scalar interval.

### Requirement: Optional registration Contact marker

When the optional `x-uid` profile is enabled, outgoing Contact URIs without that URI parameter SHALL receive one and supplied marker values SHALL be retained. A corresponding returned Contact URI that preserves the marker while changing its port SHALL remain associated with the client's binding. When the option is disabled, that marker alone SHALL establish no match.

#### Scenario: Match a registrar-adjusted Contact
- **GIVEN** an outgoing Contact with a distinct marker and a response returning that marker on the Contact with a changed port, expires 23, and message Expires 11
- **WHEN** the client processes the response with marker matching enabled
- **THEN** the corresponding binding SHALL use the explicit 23-second grant.

### Requirement: Automatic registration refresh

With automatic refresh enabled, the client SHALL schedule renewal of each maintained binding before its effective positive grant expires, subject to timely endpoint polling. It MAY group bindings in one timely renewal. An ordinary renewal SHALL preserve Call-ID, Contact, and the configured wire Expires and SHALL advance CSeq once. Disabled automatic refresh SHALL leave no renewal scheduled.

#### Scenario: Observe refresh before the granted expiry
- **GIVEN** an automatic REGISTER requesting 40 seconds, a matching 8-second grant, and a 2-second configured lead
- **WHEN** the endpoint continues polling
- **THEN** the client SHALL schedule and send renewal approximately 6 seconds after success
- **AND** the renewed REGISTER SHALL carry the original Contact and request Expires 40 with the next CSeq.

#### Scenario: Refresh contacts with different expiry sources
- **GIVEN** automatic refresh for two matching bindings, A with received Contact expires 28 and B falling back to received Expires 8
- **WHEN** the endpoint polls through the two nominal refresh deadlines
- **THEN** B SHALL be renewed before its eight-second expiry and A SHALL be renewed before its 28-second expiry
- **AND** one timely request MAY renew both.

### Requirement: Refresh lead reporting

The registration information query SHALL report whether automatic refresh is selected and the approximate time until the next scheduled registration. In the verified positive-grant timing profile, the reported schedule SHALL reflect the configured lead and the effective scheduling bound rather than exact wall-clock callback timing.

#### Scenario: Compare ordinary and bounded lead settings
- **WHEN** automatic registration receives a 28-second grant with a 5-second lead, or an 8-second grant with a 5-second or 10-second lead, or a 3-second grant with a 1-second lead
- **THEN** the next registration SHALL be scheduled about 23 seconds, 5 seconds, or 2 seconds after success respectively in that profile.

### Requirement: Refresh cancellation after deregistration

A successful explicit unregistration SHALL report removal with interval zero and cancel any pending automatic registration refresh for that client.

#### Scenario: Deregister before a scheduled renewal
- **GIVEN** a client with a scheduled automatic registration refresh
- **WHEN** an explicit unregistration completes successfully and the endpoint polls past the previous renewal deadline
- **THEN** the completion SHALL report removal and zero expiration and no renewal from the cancelled schedule SHALL be sent.

### Requirement: Registration UDP transport binding

An ordinary REGISTER submitted with an explicit live UDP transport SHALL use that transport. Selecting a transport SHALL preserve the configured Contact.

#### Scenario: Switch between live UDP transports
- **WHEN** the caller binds the client to a second live UDP transport and submits another REGISTER
- **THEN** its source socket SHALL be the second transport's socket and the Contact SHALL retain its configured value.

### Requirement: Registration Via sent-by override

A configured Via sent-by override SHALL apply only on its associated transport and SHALL survive reuse of the caller's input storage. Sending on another transport or clearing the override SHALL use the selected transport's published address for Via.

#### Scenario: Send with an override and then clear it
- **GIVEN** a Via override associated with transport A and a second live transport B
- **WHEN** the client submits requests on A, on B, and on A after clearing the override
- **THEN** the respective top Via values SHALL contain the override, the published address of B, and the published address of A.

### Requirement: Last registration transport report

The initially empty last-transport report SHALL identify the transport after the verified successful exchange. Explicit release SHALL clear the report and its registration-held reference. The report SHALL convey informational identity without granting the caller an owned transport reference.

#### Scenario: Release the reported transport
- **GIVEN** a successful REGISTER using a selected live transport
- **WHEN** the caller queries the last transport, explicitly releases it, and queries again
- **THEN** the first query SHALL identify that transport and the second query SHALL report absence.

### Requirement: Registration Service-Route exposure

A received Service-Route field on successful REGISTER SHALL be accessible in the received response supplied to the completion callback. With no configured Route list, the registration client SHALL leave subsequent REGISTER requests without a Route list. Consuming user-agent policy may use Service-Route as described in RFC 3608 §6.1.

#### Scenario: Inspect a service route without adopting it for registration
- **GIVEN** a client without configured routes
- **WHEN** a successful REGISTER response includes Service-Route and the caller later sends another REGISTER without changing configuration
- **THEN** the result SHALL expose Service-Route and the later REGISTER SHALL carry no Route from that response.
