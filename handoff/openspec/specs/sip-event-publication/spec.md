# sip-event-publication Specification

## Purpose

This capability defines how a SIP publication client creates, changes, refreshes and removes an element of event state and reports the outcome to its caller.

## Requirements

### Requirement: Publication client configuration

The publication client SHALL associate an initialized SIP endpoint, a completion callback, and an opaque caller token with the publication usage. Initialization SHALL independently retain the supplied event package, target URI, From URI, To URI and proposed expiration.

#### Scenario: Initialize with distinct addresses

- **GIVEN** separate valid resource, publisher and recipient URIs and a configured event package
- **WHEN** the caller initializes the client, reuses the input storage and prepares a PUBLISH
- **THEN** its target, From, To and Event SHALL reflect their original respective settings

### Requirement: Invalid publication addresses

Initialization SHALL report an invalid URI when the supplied target, From or To text is malformed.

#### Scenario: Reject each malformed address independently

- **WHEN** the caller initializes three clients, each with a malformed value in exactly one of the target, From and To inputs
- **THEN** each initialization SHALL report an invalid URI

### Requirement: Prepare before sending

Publication preparation SHALL return an unsent bodyless PUBLISH with one Event field for the configured package, CSeq method PUBLISH and no Contact in the base request. The caller SHALL supply package content and its Content-Type before submitting an initial publication or modification under RFC 3903 §§4.1–4.4.

#### Scenario: Prepare and complete a state-bearing request

- **WHEN** the caller prepares a publication request without submitting it
- **THEN** it SHALL receive the bodyless request with the configured Event and no default Contact
- **AND** preparation SHALL transmit no PUBLISH
- **AND** the caller SHALL be able to add the package media type and state body before submission

### Requirement: Initial publication

An initial PUBLISH SHALL carry the supplied state body and its media type and omit SIP-If-Match, as specified by RFC 3903 §§4.1–4.2.

#### Scenario: Send an initial publication

- **GIVEN** the caller intends to create a publication and supplies the package content
- **WHEN** the client submits the prepared initial operation
- **THEN** the wire request SHALL carry the supplied content with its Content-Type and no SIP-If-Match

### Requirement: Publication modification

A modification SHALL send the caller's replacement state body and its media type together with the condition for the selected publication, as specified by RFC 3903 §§4.1 and 4.4.

#### Scenario: Replace previously published state

- **GIVEN** the selected publication has a usable entity tag
- **WHEN** the caller submits a modification with a replacement document
- **THEN** the wire request SHALL carry that document with its Content-Type and one SIP-If-Match with that tag

### Requirement: Publication refresh

A refresh SHALL send a bodyless request carrying the condition for the selected publication, as specified by RFC 3903 §§4.1 and 4.3.

#### Scenario: Extend a publication without changing the state body

- **GIVEN** the selected publication has a usable entity tag
- **WHEN** the client sends a refresh
- **THEN** the wire request SHALL have an empty body and one SIP-If-Match with that tag

### Requirement: Publication removal

A removal SHALL send a bodyless request carrying the condition for the selected publication and one explicit Expires value of zero, as specified by RFC 3903 §§4.1 and 4.5.

#### Scenario: Remove one active publication

- **GIVEN** the selected publication has a usable entity tag and the client has a positive expiry preference
- **WHEN** the caller submits a prepared removal
- **THEN** the wire request SHALL have an empty body, one SIP-If-Match with that tag and Expires zero

### Requirement: Requested expiry

Expires on the wire SHALL represent decimal seconds from 0 to 4294967295. Initial, modification and refresh requests SHALL use one positive Expires when a duration is configured and omit it when leaving the choice to the compositor (RFC 3903 §§4.2–4.4, 11.1).

#### Scenario: Request a configured or server-selected lifetime

- **WHEN** the client prepares an initial, modifying or refresh request with a 90-second preference or, in a separate case, an unspecified preference
- **THEN** the request SHALL carry Expires 90 or omit Expires, respectively

### Requirement: Expiry preference updates

Updating the expiry preference SHALL affect subsequently prepared requests without transmitting a request, changing the current grant or rescheduling an already armed refresh.

#### Scenario: Change the next request while renewal is scheduled

- **GIVEN** an active automatic renewal schedule and a 90-second request preference
- **WHEN** the caller changes that preference to 120 seconds
- **THEN** the update SHALL send no request and SHALL preserve the current grant and scheduled deadline
- **AND** the refresh prepared at that deadline SHALL request 120 seconds

### Requirement: Publication route selection

Generated requests SHALL use the configured ordered Route values through the approved SIP routing contract. The client SHALL retain those values independently of their input storage.

#### Scenario: Send through a configured loose route

- **WHEN** the caller configures two loose routes, releases their source storage and sends a PUBLISH
- **THEN** the first route SHALL select the next hop, the wire Request-URI SHALL identify the configured resource and the Route values SHALL retain their order

### Requirement: Out-of-dialog publication

PUBLISH SHALL remain out of dialog under RFC 3903 §4. The client SHALL use its configured target, To and routes for later operations and SHALL disregard response To tags, Contact and Record-Route for publication routing and dialog state.

#### Scenario: Receive dialog-related fields in a publication response

- **GIVEN** a PUBLISH succeeds with a tagged To, Contact and Record-Route
- **WHEN** the client sends a later conditional PUBLISH
- **THEN** no dialog SHALL have been created and the request SHALL retain an untagged To and use its configured routing

### Requirement: Independent request identity

Each independently originated PUBLISH, including a scheduled refresh, SHALL use a globally unique Call-ID, a valid PUBLISH CSeq and a fresh top Via branch under RFC 3261 §§8.1.1.4–8.1.1.7. Transaction retransmissions and authenticated retries follow their own identity rules.

#### Scenario: Originate a modification after initial publication

- **WHEN** the client originates a modification after a completed initial publication
- **THEN** the modification SHALL use a different Call-ID and top Via branch from the initial request and its CSeq method SHALL be PUBLISH
- **AND** the publication condition SHALL identify the selected publication independently of Call-ID

### Requirement: Configured request headers

A configured extra-header list SHALL apply to generated requests, including automatic refreshes. Replacing the list SHALL replace its prior values. The client SHALL retain supplied values and their occurrence order independently of input storage. A header added only to a prepared request SHALL apply to that request.

#### Scenario: Replace a list and add a request-specific field

- **GIVEN** an earlier configured extra-header list
- **WHEN** the caller replaces it, releases the input list, and adds a different header to one prepared request
- **THEN** that request SHALL contain the replacement values in supplied order and its request-specific field
- **AND** a later automatic refresh SHALL contain the replacement values in supplied order without the earlier list or the request-specific field

### Requirement: Transport-specific Via override

A configured Via sent-by override SHALL apply only to requests sent over its designated transport. Clearing the override SHALL restore that transport's ordinary published sent-by address.

#### Scenario: Use and clear a Via override

- **WHEN** requests are sent using the designated transport, another transport, and then the designated transport after clearing the override
- **THEN** only the first send SHALL use the override

### Requirement: Successful grant and entity tag

The client SHALL treat a received 2xx as an active lease only if a non-removal operation receives one valid SIP-ETag and one valid positive Expires grant. The peer grant MAY be shorter than requested and MUST NOT exceed the requested interval. The grant SHALL govern publication lifetime measured from the compositor's receipt of the request (RFC 3903 §§4.2–4.5, 6, 11.1).

#### Scenario: Accept a shorter grant

- **GIVEN** an initial request proposing 90 seconds
- **WHEN** the client receives a matching 200 with one valid SIP-ETag and Expires 60
- **THEN** it SHALL recognize the publication with the returned tag and the 60-second grant
- **AND** the configured request preference SHALL remain 90 seconds

### Requirement: Opaque condition on dispatch

For each conditional send, the client SHALL use the latest usable SIP-ETag for the selected publication, resource and event package as the sole SIP-If-Match value. It SHALL preserve the complete opaque token text as specified by RFC 3903 §§4.3–4.5 and 11.3.

#### Scenario: Replace the condition after a refresh

- **GIVEN** an active publication and a bodyless refresh using its current tag
- **WHEN** the refresh succeeds with a positive grant and the new tag `AbC-7.x`, and the caller next submits a modification
- **THEN** the modification SHALL send exactly one SIP-If-Match with `AbC-7.x`

#### Scenario: Keep conditions separate at the same address

- **GIVEN** two different publications at the same resource have distinct valid tags
- **WHEN** the caller refreshes either publication
- **THEN** the refresh SHALL carry only the tag for the selected publication

### Requirement: Incomplete successful response

For a 2xx without exactly one valid SIP-ETag and one valid Expires, the client SHALL expose the received SIP status and response without confirming or scheduling renewal of a lease from that response. A 200 missing SIP-ETag after a conditional publication SHALL clear the stored tag (RFC 3903 §§4.2–4.5, 6).

#### Scenario: Receive success without a required field

- **WHEN** the client receives a 200 missing SIP-ETag or, in a separate exchange, missing Expires
- **THEN** completion SHALL identify the received response as SIP 200
- **AND** the response SHALL establish no usable lease or new renewal schedule

#### Scenario: Do not reuse the previous tag after a success without a tag

- **GIVEN** a manually maintained publication sends a conditional request with its current tag
- **WHEN** a matching 200 contains Expires but no SIP-ETag
- **THEN** completion SHALL report local success in processing the received 200 without a usable condition
- **AND** a later explicitly initiated PUBLISH with a body SHALL omit SIP-If-Match.

#### Scenario: Receive an ambiguous or invalid success

- **WHEN** a 200 contains multiple SIP-ETag fields or an invalid Expires
- **THEN** it SHALL remain observable as a received 200 and SHALL produce no new usable grant or automatic renewal.

### Requirement: Expired publication condition

The client SHALL retire the publication's tag on expiration or successful removal. A zero grant ends the publication immediately, and a tag accompanying that grant SHALL be unusable for later conditional requests under RFC 3903 §§4.2–4.5 and 6.

#### Scenario: Receive a zero grant

- **WHEN** a 200 with Expires zero and a valid tag completes a removal or an initial PUBLISH
- **THEN** the client SHALL expose the zero grant and SHALL have no usable condition or automatic renewal for that publication

#### Scenario: Allow a positive grant to expire

- **GIVEN** an active publication with automatic renewal disabled
- **WHEN** the granted lifetime elapses and the caller attempts a conditional refresh
- **THEN** the expired tag SHALL appear in no wire request

### Requirement: Failed condition

On receiving 412 for a conditional PUBLISH, the client SHALL discard the rejected tag and SHALL refrain from retrying with it under RFC 3903 §5. Continued publication SHALL require the caller's intent to originate a new initial operation with a state body.

#### Scenario: Continue after a failed modification

- **GIVEN** a modification with a validly formed condition
- **WHEN** the peer returns 412 and the caller later requests a new initial publication with state
- **THEN** the callback SHALL expose the 412 and the failed conditional request SHALL not be repeated
- **AND** the new initial request SHALL carry the supplied body and no SIP-If-Match

#### Scenario: Failed removal without intent to publish again

- **WHEN** the peer returns 412 to removal and the caller requests no new publication
- **THEN** the client SHALL send no initial PUBLISH as a consequence of that failure

### Requirement: Conditional operation without a usable tag

A modification, refresh or removal without a usable condition at transmission time SHALL fail locally without transmitting that request or converting it into an initial publication.

#### Scenario: Dispatch removal after tag invalidation

- **GIVEN** a removal is queued behind a conditional request for the same publication
- **WHEN** the outstanding request is rejected with 412 and the removal becomes eligible for dispatch
- **THEN** the removal SHALL fail locally without sending either a conditional or unconditional PUBLISH

### Requirement: New requests for the same Request-URI

The publishing agent SHALL wait for a final response or timeout before originating another new PUBLISH for the same Request-URI, as specified by RFC 3903 §4. The client's queue applies per publication client. The caller SHALL coordinate independent clients targeting the same Request-URI to satisfy the rule.

#### Scenario: Coordinate two publishing clients for one resource

- **GIVEN** two publication clients target the same Request-URI and the first has an outstanding PUBLISH
- **WHEN** the caller coordinates a new operation on the second client
- **THEN** the second operation SHALL wait for the first request's final response or timeout

#### Scenario: Receive only a provisional response

- **GIVEN** a second publication is waiting on the same client
- **WHEN** the outstanding PUBLISH receives a provisional response
- **THEN** the waiting operation SHALL remain unsent until a final response or timeout

### Requirement: Submission and busy policy

Immediate submission SHALL start the operation asynchronously with an acceptance result. The client SHALL capture its queue policy at creation, with queueing enabled by default. While the client is busy, enabled queueing SHALL return a distinct pending result. Disabled queueing SHALL return busy without transmitting or delivering a completion for that rejected request.

#### Scenario: Submit again while a request is outstanding

- **WHEN** a caller submits a second PUBLISH before the first completes, once using the default policy and once with queueing disabled
- **THEN** the second submission SHALL report pending or busy, respectively
- **AND** the busy case SHALL send no second request or issue its completion callback

### Requirement: Deferred dispatch order

During ordinary serial completion, pending requests on one client SHALL dispatch in submission order, after the preceding operation's completion callback. A pending request SHALL preserve its submitted body and proposed Expires. A pending conditional request SHALL use the usable tag at actual dispatch.

#### Scenario: Queue two modifications behind a refresh

- **GIVEN** an outstanding refresh and two queued modifications with distinct bodies and proposed durations
- **WHEN** the refresh and first modification each complete successfully with changed usable tags
- **THEN** each completion callback SHALL precede transmission of the next queued request
- **AND** each modification SHALL carry its own submitted body and proposed Expires and the tag granted by the preceding success

### Requirement: Submitted request ownership

A valid send call SHALL consume one caller-owned reference to the prepared request, including upon pending acceptance or busy refusal. The caller SHALL remain responsible for any independently retained reference.

#### Scenario: Keep a caller reference through a busy refusal

- **GIVEN** a valid prepared request with two caller-held references and queueing disabled
- **WHEN** its submission is refused as busy
- **THEN** the client SHALL consume the submitted reference and the separately retained reference SHALL remain usable by the caller

### Requirement: Publication completion context

Completion SHALL identify the client and caller token and expose local status, SIP code and reason, optional response and renewal interval. Receiving a final 403, 408, 412, 423 or 503 SHALL report local success in processing the peer response, preserving its code, reason and response. For received 403, 408, 423 or 503 the renewal interval SHALL be unspecified.

#### Scenario: Receive a final rejection

- **WHEN** a submitted publication receives 403, 408, 412, 423 or 503 with a reason phrase
- **THEN** the callback SHALL identify the client and original token, expose the received status, reason and response, and report successful receipt in local status
- **AND** it SHALL report an unspecified renewal interval after 403, 408, 423 or 503

### Requirement: Non-INVITE timeout completion

The transaction SHALL follow the approved non-INVITE contract. On transaction timeout before a final response, publication completion SHALL report outcome 408 with local success and no received response or next renewal interval. A received final 408 SHALL retain its response and reason.

#### Scenario: Distinguish timeout from a received 408

- **WHEN** one PUBLISH receives no final before the transaction deadline and another receives a matching final 408
- **THEN** each callback SHALL expose code 408
- **AND** only the received final SHALL expose a received response
- **AND** the local timeout SHALL generate no wire 408 or ACK

### Requirement: Local send failure

A local send failure SHALL be distinguishable from receipt of a peer final. Its callback MAY run before the submission returns the local error. If both are delivered, they SHALL describe one failed operation. A synthetic SIP result code SHALL carry no received response.

#### Scenario: Fail transmission during submission

- **WHEN** submission attempts transmission and a local send failure is reported through both completion and the call result
- **THEN** the callback and return SHALL describe one outcome with a local error and no peer response

### Requirement: Destruction of a publication client

Destruction SHALL cancel local renewal, discard deferred requests and suppress pending completion callbacks for that client. Destruction SHALL send no removal request. A previously transmitted transaction MAY finish under the transaction layer. A caller SHALL keep its token valid until a callback already executing on another thread returns.

#### Scenario: Destroy a client with outstanding work

- **GIVEN** one request has been sent and another is queued
- **WHEN** the caller destroys the client before completion and the peer later answers
- **THEN** processing the result SHALL invoke no pending publication callback and transmit neither the queued request nor a removal

#### Scenario: Destroy an idle client with renewal armed

- **WHEN** the caller destroys the client and the endpoint processes events through its former renewal deadline
- **THEN** no refresh or removal SHALL be sent for that client

### Requirement: Automatic refresh scheduling

With automatic refresh enabled, acceptance of a positive grant and usable tag SHALL schedule renewal before the granted lifetime elapses while the endpoint processes events. The resulting refresh SHALL use the requested expiry preference, have its own completion, and schedule a new deadline on a further usable positive grant.

#### Scenario: Renew using a shortened grant

- **GIVEN** automatic refresh is enabled and a request proposes 90 seconds
- **WHEN** the peer grants 30 seconds with a valid tag and endpoint events are processed promptly
- **THEN** a bodyless conditional refresh SHALL be initiated before the 30-second grant elapses and SHALL request 90 seconds
- **AND** a further success with a different tag and positive grant SHALL determine the next renewal

#### Scenario: Maintain a one-second grant

- **GIVEN** automatic maintenance is enabled and endpoint events can be processed promptly
- **WHEN** the compositor grants a one-second lease and a usable tag
- **THEN** the client SHALL schedule its conditional refresh within the granted lifetime.

### Requirement: Renewal interval reporting

For an automatically maintained publication with a usable positive grant, completion SHALL report the negotiated interval used for maintenance, independently of the refresh deadline. A zero grant for an automatically maintained publication SHALL report zero, including successful removal that stopped its timer during preparation. In manual mode the interval SHALL remain unspecified, including when wire Expires is zero.

#### Scenario: Receive a shorter grant with automatic refresh disabled

- **WHEN** a manually maintained publication succeeds with Expires 60 and a valid tag
- **THEN** its callback SHALL report an unspecified renewal interval while its response exposes the 60-second grant

#### Scenario: Schedule an automatic refresh on success

- **WHEN** a successful publication with a usable tag grants eight seconds in automatic renewal mode
- **THEN** completion SHALL report eight seconds as its renewal interval and expose Expires eight in the response
- **AND** the client SHALL set its transmission deadline for the refresh before the grant expires.

#### Scenario: Report a zero grant when publishing

- **GIVEN** two clients use automatic and manual renewal modes respectively
- **WHEN** each publication receives a successful response with Expires zero
- **THEN** completion SHALL report interval zero for the automatic client and unspecified for the manual client
- **AND** neither SHALL schedule automatic renewal.

#### Scenario: Report zero on explicit removal when automatic maintenance was enabled

- **GIVEN** an automatically maintained publication and a separate manually maintained publication
- **WHEN** each client prepares removal and receives a successful removal response with Expires zero
- **THEN** the former SHALL report interval zero and the latter SHALL report it as unspecified
- **AND** both publications SHALL end without an automatic renewal.

### Requirement: Stop automatic renewal during preparation

Preparing publication with automatic refresh disabled or preparing explicit removal SHALL stop an armed automatic refresh, even if the request is released unsent. Stopping local refresh SHALL leave the peer grant in effect until expiration or a successful operation changes it.

#### Scenario: Prepare and discard a removal

- **GIVEN** an armed automatic refresh for an active publication
- **WHEN** the caller prepares a removal, releases it unsent and processes events through the previous renewal deadline
- **THEN** no automatic refresh or removal SHALL be transmitted
- **AND** the local action SHALL provide no confirmation of remote removal

#### Scenario: Disable automatic renewal during publication preparation

- **GIVEN** an armed automatic refresh
- **WHEN** the caller prepares a publication with automatic refresh disabled
- **THEN** the armed refresh SHALL be canceled even if the application never submits the prepared request

### Requirement: Failed automatic refresh

A failed automatic refresh that receives 423 or 503 or reaches the non-INVITE timeout SHALL complete with its failure and SHALL schedule no further automatic refresh based on that outcome.

#### Scenario: Fail a scheduled renewal

- **WHEN** three otherwise valid automatic refresh attempts in separate exchanges respectively receive 423, receive 503 and time out without a final
- **THEN** each SHALL expose its outcome without a new grant or a subsequent automatic refresh scheduled by that result

### Requirement: Expose interval too brief

The client SHALL expose a received 423 and its response, including Min-Expires when present, without automatically retrying or updating the expiry preference. Under RFC 3903 §§5–6 the caller MAY retry the intended operation with Expires at least the valid indicated minimum.

#### Scenario: Let the caller choose whether to retry

- **GIVEN** an initial request proposes 30 seconds
- **WHEN** the peer returns 423 with Min-Expires 60
- **THEN** the callback SHALL expose 423 and the 60-second minimum without changing the 30-second preference or sending a retry
- **AND** the caller SHALL be able to update that preference to 60 seconds and submit a new initial publication

### Requirement: PUBLISH authentication credentials

The publication client SHALL support Digest credentials and optional delegation to a designated live authentication session. Querying the publication client's authentication session SHALL return its own associated session, including while challenges are delegated. Clearing the delegation SHALL restore use of its own session under the approved authentication contract.

#### Scenario: Answer a challenge through delegation

- **GIVEN** a publication client with no matching local credential and a live shared session with a matching credential
- **WHEN** a delegated PUBLISH receives a usable 401
- **THEN** the authenticated retry SHALL use the shared session's applicable credential while the client authentication query SHALL still return its own session
- **AND** after detachment, a separate exchange with a locally installed matching credential SHALL use the local credential

### Requirement: Authenticated continuation of a PUBLISH

A handled 401 or 407 SHALL follow the approved authentication and non-INVITE contracts. The new transaction SHALL retain the operation's target, From, untagged To, Call-ID, Event, Expires, condition and any media type and body, increment CSeq, and use a fresh top Via branch. Only the continuation's final outcome SHALL complete the publication operation.

#### Scenario: Answer an origin challenge to initial publication

- **WHEN** an initial PUBLISH receives a usable 401 with matching credentials
- **THEN** the retry SHALL carry Authorization and preserve the original operation, including its body and absent condition
- **AND** it SHALL retain Call-ID, increment CSeq and use a fresh branch
- **AND** the handled 401 SHALL produce no ACK or terminal publication callback

#### Scenario: Answer a proxy challenge to modification

- **WHEN** a conditional modification receives a usable 407 with matching credentials
- **THEN** the retry SHALL carry Proxy-Authorization and preserve its body, Content-Type and applicable condition
- **AND** the final result of the continuation SHALL be the publication completion

### Requirement: Unusable publication challenge

When a 401 or 407 cannot be answered for lack of usable credentials, the client SHALL complete with a local authentication failure and the original challenge status and response. It SHALL send no authenticated retry for that challenge.

#### Scenario: Receive an unmatched realm challenge

- **WHEN** a PUBLISH receives 407 with no usable credential for the challenge
- **THEN** the callback SHALL expose the local failure and the received 407 with its response, and no retry SHALL be transmitted
