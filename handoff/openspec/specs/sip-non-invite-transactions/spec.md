# sip-non-invite-transactions Specification

## Purpose

Define observable client and server transaction behavior for ordinary SIP methods using the non-INVITE state machine, including state notifications, matching, retransmission, cleanup, and stateful endpoint operations. SIP routing supplies destinations, the endpoint drives event processing, and the runtime lifetime contract applies to retained resources.

## Requirements

### Requirement: Transaction service lifecycle

Initializing the transaction service on a fresh live endpoint SHALL make an empty registry available. A quiescent service with no remaining transactions or held references SHALL support explicit destruction.

#### Scenario: Initialize after quiescent destruction

- **GIVEN** a quiescent service with no remaining transactions or held references
- **WHEN** the caller destroys the service and its endpoint, then initializes the service on a fresh endpoint
- **THEN** the new transaction registry SHALL be available and empty

### Requirement: Direct client transaction creation

Direct creation for an ordinary prepared OPTIONS request SHALL register a client transaction in Null before sending and SHALL expose the role, method and CSeq. It SHALL preserve an explicit Via branch or supply a unique SIP magic-cookie branch if absent, adding a top Via when needed.

#### Scenario: Register before sending

- **WHEN** the caller creates separate client transactions for two OPTIONS requests without Via and a third with a supplied branch
- **THEN** each transaction SHALL be registered in Null with its request method and CSeq
- **AND** the first two SHALL have distinct branches beginning with `z9hG4bK`, while the third SHALL retain its supplied branch
- **AND** creation alone SHALL send no request or owner notification

### Requirement: Direct server transaction initialization

Direct creation from a valid received OPTIONS SHALL register a server transaction in Null. Feeding the initial request SHALL enter Trying and notify the transaction owner synchronously with a received-message event and the previous state. During that event the receive context SHALL identify the new transaction.

#### Scenario: Feed the original request

- **GIVEN** a transaction owner and a separate endpoint module also registered for transaction-state events
- **WHEN** the caller creates a server transaction and feeds its original receive context
- **THEN** the owner SHALL observe Null to Trying with the receive context associated before the call returns
- **AND** the other module SHALL receive no state notification for this transaction

### Requirement: Wire transaction matching

Under RFC 3261 §§17.1.3 and 17.2.3, a response accepted by transport SHALL match an ordinary client transaction by top Via branch and CSeq method. An ordinary request with a magic-cookie branch SHALL match a server transaction by top Via branch, sent-by and method.

#### Scenario: Route ordinary matched messages

- **GIVEN** live OPTIONS client and server transactions with normal magic-cookie branches
- **WHEN** the endpoint receives a valid response matching the client's branch and CSeq method and a retransmission matching the server's branch, sent-by and method
- **THEN** each message SHALL reach its existing transaction

### Requirement: Unmatched message disposition

When transaction matching has run, an unmatched ordinary request SHALL proceed to the SIP core, which may establish a new transaction. An unmatched response SHALL be silently discarded by a SIP element other than a stateless proxy, under RFC 6026 §§8.9–8.10. Earlier endpoint observation follows the SIP endpoint contract.

#### Scenario: Process an unmatched request and response

- **GIVEN** a transaction-aware endpoint that is acting as a user agent
- **WHEN** a valid new OPTIONS has no matching server transaction and a valid response has no matching client transaction
- **THEN** the request SHALL be available to the core
- **AND** the response SHALL produce no delivery to a client transaction or forwarding

### Requirement: Opaque transaction lookup

The transaction service SHALL support lookup by an opaque identifier derived from ordinary receive data, the requested role and method. A lookup with no matching registered transaction SHALL return absence.

#### Scenario: Look up a client using its normal response

- **GIVEN** a registered OPTIONS client transaction and an ordinary response carrying its branch
- **WHEN** the caller derives lookup identifiers using the client role and OPTIONS, the opposite role, and the client role with REGISTER
- **THEN** only the identifier derived with the client role and OPTIONS SHALL retrieve that transaction

### Requirement: Lookup ownership and retirement

A lookup without retention SHALL borrow the live registered transaction. A successful retained lookup SHALL yield a reference the caller releases when finished. Registry removal SHALL end lookup eligibility even if that reference keeps the retired transaction readable.

#### Scenario: Retain a server transaction through cleanup

- **GIVEN** a retained lookup result for a server transaction
- **WHEN** the transaction is terminated and endpoint polling completes cleanup
- **THEN** a fresh lookup SHALL miss and the retained result SHALL still expose Destroyed
- **AND** its owner SHALL already have received the terminal notifications

### Requirement: Caller-supplied transaction lifetime

Direct client creation SHALL support a live caller-supplied shared lifetime under the runtime lifetime contract. A separately held reference SHALL keep the retired object readable until released.

#### Scenario: Observe last-reference completion

- **GIVEN** a client transaction using a supplied lifetime with a caller reference and a registered release notification
- **WHEN** the transaction is retired and the caller subsequently releases the last reference
- **THEN** it SHALL be readable after retirement while the caller still owns the reference
- **AND** the last release SHALL invoke the registered lifetime notification once

### Requirement: Merged request query

A merged-request query under RFC 3261 §8.2.2.2 SHALL identify an ongoing related server transaction for an untagged request with equal From tag, Call-ID and CSeq that does not match that transaction. Querying the original matching request or a To-tagged request SHALL return no merged transaction.

#### Scenario: Compare a second path with an ordinary retransmission

- **GIVEN** an ongoing OPTIONS server transaction
- **WHEN** the caller queries an untagged request with the same From tag, Call-ID and CSeq on a distinct branch, the matching retransmission, and a request with an unrelated Call-ID
- **THEN** only the second-branch request SHALL identify the ongoing transaction as merged

### Requirement: Synchronous local termination

Explicit local termination of a prepared unsent non-INVITE client SHALL notify its owner of Terminated with the supplied local status before returning. Endpoint cleanup SHALL remove it from the registry.

#### Scenario: Terminate an unsent client locally

- **WHEN** the caller terminates an unsent OPTIONS client with local status 487 and processes endpoint events
- **THEN** the owner SHALL have received Terminated with status 487 during termination
- **AND** the transaction SHALL become unsearchable without any remote response

### Requirement: Delayed local termination

Delayed local termination requested for a non-INVITE server in Trying SHALL return before the transition. Endpoint polling SHALL deliver Terminated with the requested local status and remove the transaction from active lookup. The operation SHALL emit no SIP response.

#### Scenario: Schedule retirement of a Trying server

- **GIVEN** a registered OPTIONS server transaction in Trying
- **WHEN** the caller schedules delayed termination with local status 503 and polls through the deadline
- **THEN** the transaction SHALL remain searchable immediately after scheduling
- **AND** the owner SHALL later receive Terminated with local status 503 and lookup SHALL miss
- **AND** the peer SHALL receive no wire response from termination

### Requirement: Direct client send state

A successful initial send of an ordinary prepared non-INVITE client transaction SHALL enter Calling, the public label for the initial client phase described as Trying in RFC 3261 §17.1.2.2. The owner SHALL receive a transmit-caused state notification.

#### Scenario: Start an OPTIONS transaction

- **GIVEN** a prepared client transaction in Null
- **WHEN** its initial send succeeds
- **THEN** the owner SHALL observe Null to Calling with a transmit event

### Requirement: Unreliable client retransmissions

Over UDP, Timer E SHALL start at T1, double subsequent intervals in the initial client phase up to T2 and continue at T2 after the next expiry in Proceeding, as specified by RFC 3261 §17.1.2.2. Retransmissions SHALL retain the destination and request transaction identity.

#### Scenario: Continue at the interval cap after Trying

- **GIVEN** an OPTIONS request over UDP with no response until E reaches T2
- **WHEN** the peer sends 100 and later sends the final response
- **THEN** the peer SHALL observe retransmissions starting at T1 with doubled intervals up to T2, then at T2 while awaiting the final
- **AND** the requests SHALL share their peer tuple, method, CSeq, Call-ID and Via branch

### Requirement: Reliable client sends before a final response

The client transaction SHALL send its request once on TCP without scheduling Timer E retransmissions, including when a provisional response arrives or no response arrives.

#### Scenario: Continue waiting after a TCP provisional

- **GIVEN** an ordinary OPTIONS sent over an established TCP connection
- **WHEN** the peer sends 100 and waits before its final response
- **THEN** the transaction SHALL send no repeat OPTIONS while waiting

### Requirement: Client provisional callback ordering

While the client is Calling or Proceeding, a matching 100 SHALL reach the response callback before the corresponding receive-caused Proceeding event. The first SHALL move Calling to Proceeding, and a subsequent delivered 100 while Proceeding SHALL produce a state notification with Proceeding as both previous and current state.

#### Scenario: Receive two provisionals

- **WHEN** a single endpoint poller processes two ordinary matching 100 responses before the final
- **THEN** each response callback SHALL precede its respective state callback
- **AND** the first state event SHALL enter Proceeding and the second SHALL report Proceeding to Proceeding

### Requirement: Client final response processing

The first matching final response SHALL stop request retransmission and reach the response callback before the receive-caused Completed event, whether the transaction was Calling or Proceeding. The transaction SHALL preserve that final status through normal termination.

#### Scenario: Receive a final directly and after a provisional

- **WHEN** one UDP client receives a matching 403 directly and another receives a matching 200 after 100
- **THEN** each SHALL deliver its final to the response callback before entering Completed and SHALL stop retransmitting without sending an ACK
- **AND** each normal terminal event SHALL retain its final status

### Requirement: Client response suppression after completion

While a UDP non-INVITE client remains Completed, it SHALL absorb subsequent matching responses without delivering them to the transaction user or sending an ACK. It SHALL retain the final status and original Timer K deadline without restarting Timer E, as specified by RFC 3261 §17.1.2.2.

#### Scenario: Duplicate a UDP final

- **GIVEN** a client has completed on an ordinary 200 over UDP
- **WHEN** the peer repeats the matching final during Completed
- **THEN** the response callback count SHALL remain unchanged and no ACK SHALL be sent

#### Scenario: Ignore a late provisional during Completed

- **GIVEN** a UDP client has completed on a matching 200 and Timer K is pending
- **WHEN** a matching 100 arrives before K expires
- **THEN** the transaction SHALL remain Completed with status 200 and preserve the deadline
- **AND** there SHALL be no response callback, ACK or resumption of request retransmissions

### Requirement: Client completion retention

Timer K SHALL retain a completed UDP client for T4 under RFC 3261 §17.1.2.2. A completed TCP client SHALL have no positive K wait. Timer processing SHALL notify the owner of Terminated followed by Destroyed.

#### Scenario: Compare client completion on UDP and TCP

- **GIVEN** a positive configured T4 and ordinary final responses on both transports
- **WHEN** the endpoint polls through cleanup after both have reported Completed
- **THEN** the UDP transaction SHALL retain Completed until its T4 deadline is due
- **AND** the TCP transaction SHALL be eligible for cleanup with zero protocol wait
- **AND** both SHALL notify Terminated followed by Destroyed

### Requirement: Client deadline and local timeout outcome

Timer F SHALL apply from initial send on UDP and TCP. A provisional response SHALL leave that deadline unchanged. Expiry before a final SHALL produce timer-caused local status 408 and termination without a response callback for the timeout or a generated SIP 408 or ACK.

#### Scenario: Provisional response without a final

- **GIVEN** a UDP OPTIONS client with a configured overall deadline
- **WHEN** a matching 100 is followed by silence through that deadline
- **THEN** it SHALL report the received 100 and a timer-caused local timeout at the original deadline, subject to polling
- **AND** the timeout SHALL cause no response callback or generated SIP message

### Requirement: Client retransmission limit

An enabled UDP retransmission limit SHALL bound repeats independently of Timer F. If the limit is exhausted before the overall timeout and another retransmission becomes due, the client SHALL report a local timeout instead of retransmitting again.

#### Scenario: Cap repeats at two

- **GIVEN** a silent UDP peer, a limit of two and an overall deadline later than the third retransmission would be due
- **WHEN** the endpoint processes the relevant deadlines
- **THEN** the peer SHALL receive the original request and exactly two retransmissions
- **AND** the next retransmission deadline SHALL cause a local timer timeout

### Requirement: Transaction timer profiles

The default configuration SHALL expose T1 of 500 ms, T2 of 4 s, T4 of 5 s and TD of 32 s. In the configurable profile the clients' Timer F and the UDP servers' Completed wait SHALL follow TD independently of T1. The default TD agrees with the nominal 64 × T1 duration in RFC 3261 §§17.1.2.2 and 17.2.2.

#### Scenario: Override T1 and TD independently

- **GIVEN** T1 shortened to 20 ms and TD set to 900 ms for new transactions
- **WHEN** the endpoint times out a silent client and processes the cleanup of a UDP server after a final
- **THEN** the deadlines SHALL each use 900 ms, measured from client send and server completion respectively, subject to endpoint polling

#### Scenario: Leave TD unchanged

- **GIVEN** a transaction service with a positive effective TD
- **WHEN** the caller changes T1 while supplying zero for TD through the timer update operation
- **THEN** the effective TD SHALL remain unchanged

### Requirement: Server duplicate handling before replies

A matching UDP request retransmission while the server transaction is Trying and has sent no response SHALL produce no wire response, further state notification or request redelivery.

#### Scenario: Repeat an unanswered OPTIONS

- **GIVEN** one OPTIONS already delivered to its server transaction owner and no user response
- **WHEN** the server receives a matching retransmission
- **THEN** it SHALL remain Trying without an additional owner callback or wire response

### Requirement: Server provisional sends and replay

Sending the first supplied 100 SHALL enter Proceeding with a transmit-caused notification. A later supplied 100 in Proceeding SHALL replace the replayable response and emit a transmit-caused notification with unchanged state. A matching UDP retransmission in Proceeding SHALL replay the latest response without another application request delivery or state notification.

#### Scenario: Replay the latest provisional

- **GIVEN** a UDP OPTIONS transaction that has sent two explicit 100 responses with distinct reasons
- **WHEN** the server receives a matching retransmission
- **THEN** it SHALL return the latest 100 with its reason and remain Proceeding
- **AND** the retransmission SHALL cause no additional application request delivery or state notification

### Requirement: Server final sends and replay

The first supplied final SHALL be transmitted and enter Completed with a transmit-caused notification from Trying or Proceeding, as specified by RFC 3261 §17.2.2 and verified erratum 1470. In Completed the server SHALL discard further finals from the transaction user and SHALL replay the original final on matching UDP request retransmissions without application redelivery, another Completed event or deadline restart.

#### Scenario: Send a direct final or a final after a provisional

- **WHEN** a UDP server sends a final 200 directly from Trying in one exchange and a final 486 after 100 in another
- **THEN** each SHALL enter Completed with the corresponding final status
- **AND** a later matching retransmission during Completed SHALL receive the respective final and SHALL leave the original completion deadline in effect

#### Scenario: Discard a second final supplied by the transaction user

- **GIVEN** a UDP server transaction in Completed after it sent a 200
- **WHEN** the transaction user supplies an additional 486 before cleanup
- **THEN** the transaction SHALL emit no 486 and a matching retransmission SHALL still receive the original 200

### Requirement: Server response transmission cadence

An ordinary non-INVITE server transaction SHALL send no periodic retransmissions of the latest response. Explicit provisional and final responses on a live TCP connection SHALL use that incoming connection as described in SIP routing.

#### Scenario: Observe response output without retransmitted requests

- **GIVEN** a UDP peer that sends one request and a TCP peer that sends one request on an open connection
- **WHEN** their respective owners each sends one provisional and one final without further incoming requests
- **THEN** each peer SHALL receive one response for each explicit send without an extra periodic copy
- **AND** the TCP peer SHALL receive both responses on the original connection

### Requirement: Server completion retention

Timer J SHALL bound Completed retention after the initial final send. It SHALL use the UDP completion deadline of the selected timer profile or zero on TCP. Polling through expiry SHALL notify Terminated followed by Destroyed with the final status preserved.

#### Scenario: Compare server cleanup on two transports

- **GIVEN** successful finals over IPv4 UDP and TCP and a positive configured UDP completion deadline
- **WHEN** the endpoint processes cleanup
- **THEN** the UDP transaction SHALL remain Completed until its deadline is due
- **AND** the TCP transaction SHALL be eligible for cleanup with zero protocol wait
- **AND** both SHALL report Terminated and Destroyed with the final status

### Requirement: Stateful send reference ownership

A successful direct transaction send SHALL consume the submitted transmit reference. A send rejected at the call boundary SHALL leave that reference with the caller. A separate caller reference SHALL remain independently owned.

#### Scenario: Retain an independent send reference

- **GIVEN** a transmit object with a reference reserved for sending and another held by the caller
- **WHEN** a direct transaction send succeeds
- **THEN** the submitted reference SHALL transfer to the send operation and the caller SHALL retain the independent reference

### Requirement: Wire provisional restrictions

A SIP element in the non-INVITE responding role SHALL send only 100 as a provisional response under RFC 4320 §4.1. On unreliable transport it SHALL wait until the nominal time at which Timer E first resets to T2. On reliable transport it MAY send 100 earlier. If no response has been sent by the threshold, the element SHALL send 100.

#### Scenario: Long-running response with default timers

- **GIVEN** an ordinary UDP request whose final is still pending at the default 3.5 s threshold
- **WHEN** the responding element reaches that threshold without a prior response
- **THEN** it SHALL send 100 and SHALL have sent no provisional before the threshold

### Requirement: Wire timeout restriction

A transaction-stateful SIP element MUST NOT send a wire 408 for a non-INVITE request, as specified by RFC 4320 §4.2. Local timeout outcomes retain their separate transaction meaning.

#### Scenario: Transaction expires locally

- **WHEN** a non-INVITE transaction reports local timeout status 408
- **THEN** the stateful SIP element SHALL emit no 408 in response to that timeout

### Requirement: Composite server response construction

The composite responder SHALL create a server transaction and submit the requested final for a valid new UDP OPTIONS. It SHALL support optional reason, extra headers, counted body and transaction output. Supplied header and body contents SHALL survive release of their input storage while available for replay. It SHALL preserve the source header list and the request's Call-ID and CSeq.

#### Scenario: Respond with a counted body

- **WHEN** the caller sends a composite 200 with a custom reason, an extra field and a body containing an embedded zero
- **THEN** the peer SHALL receive that reason, field, content type and complete counted body with the request's Call-ID and CSeq
- **AND** the source header list SHALL remain intact
- **AND** if the peer repeats the matching request during Completed after input storage is released, it SHALL receive the same response values

### Requirement: Composite response handle ownership

For the immediate composite UDP final path the optional returned transaction SHALL be the borrowed server transaction identified in the inline Trying and Completed notifications. The ordinary server timer lifecycle SHALL advance it through terminal states without requiring the caller to release that borrowed handle.

#### Scenario: Observe a borrowed composite handle

- **WHEN** the composite responder submits an immediate final and the caller requests the transaction
- **THEN** the notifications SHALL identify the returned transaction in Trying and Completed before return
- **AND** subsequent cleanup SHALL occur without a separate handle release

### Requirement: Convenience request completion

For an accepted out-of-dialog UDP OPTIONS sent through the stateful request helper, the completion callback SHALL receive its caller token and the final transaction event once. A provisional response SHALL produce no completion callback. The convenience timeout argument SHALL supply no independent deadline in this profile.

#### Scenario: Provisional and delayed final

- **GIVEN** a call using a convenience timeout argument shorter than the interval between a provisional and a final, with the final still within the configured transaction deadline
- **WHEN** the peer sends 100 and then 200
- **THEN** the caller SHALL receive one completion with the original token and a received-message event with status 200

### Requirement: Alternate destination after server failure

For an ordinary stateful UDP OPTIONS with failover enabled and no returned transaction handle requested, a 503 from the first of two available candidates SHALL advance to the second candidate in a new transaction under RFC 3263 §4.3. The next send SHALL keep Call-ID and CSeq and use a fresh branch. Only the last attempt SHALL complete the caller callback.

#### Scenario: Recover through a second candidate

- **GIVEN** a resolved UDP candidate list with two available entries and the eligible failover settings
- **WHEN** the first peer returns 503 and the second returns 200
- **THEN** the second peer SHALL see OPTIONS with the same Call-ID and CSeq and a different top Via branch
- **AND** the caller SHALL receive a single final completion with status 200

### Requirement: Alternate eligibility on timeout

In the eligible UDP failover profile a timeout after complete silence SHALL advance to an available alternate using a new branch. After a provisional from the first candidate followed by silence, the helper SHALL report a local timeout and make no alternate attempt.

#### Scenario: Compare silent and provisional-only candidates

- **GIVEN** two resolved UDP candidates, failover enabled and no returned transaction handle requested
- **WHEN** the first candidate is silent in one exchange and sends only 100 in another
- **THEN** the first exchange SHALL attempt the next candidate after timeout
- **AND** the second SHALL complete locally with timer status 408 while leaving the second candidate unused

### Requirement: Suppressed convenience failover

Disabling failover or requesting the client transaction handle SHALL suppress alternate attempts in the two-candidate UDP 503 case. A normal final 486 SHALL complete on the first attempt even with failover enabled. A client handle returned on successful submission SHALL be owned and require caller release.

#### Scenario: Report the first candidate's result

- **WHEN** an ordinary OPTIONS receives 503 with failover disabled or with a client handle requested, or receives 486 with failover enabled
- **THEN** the callback SHALL report the received final once without sending to the second candidate
- **AND** the caller SHALL hold a releasable reference if it requested and received a client handle

### Requirement: Opt-in pending transport report

The stateful request helper SHALL allow the caller to opt in to a borrowed transport report before submission. The current UDP transport SHALL be reportable while the followed attempt is pending and absent before send, after completion and when following was omitted. Releasing the pending report SHALL clear it without ending the transaction.

#### Scenario: Release transport reporting during an attempt

- **GIVEN** an opted-in OPTIONS and an active UDP attempt
- **WHEN** the caller reads and then releases the transport report before polling the final response
- **THEN** the initial query SHALL identify the live UDP transport
- **AND** the next query SHALL return absence while the transaction remains eligible to complete normally
