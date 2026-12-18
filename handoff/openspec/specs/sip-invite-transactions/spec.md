# sip-invite-transactions Specification

## Purpose

Define INVITE client and server transaction behavior, including response delivery, timeout, non-success transaction ACK and coordination with the separate CANCEL transaction. Successful transactions follow RFC 6026 while the dialog layer owns successful ACK construction and session policy.

## Requirements

### Requirement: INVITE client initiation

A prepared INVITE client transaction SHALL start in Null. Successful initial submission SHALL send the INVITE through the selected transport and notify its owner of a transmit-caused transition to Calling.

#### Scenario: Submit the initial INVITE

- **GIVEN** a prepared INVITE client transaction in Null
- **WHEN** the caller submits it successfully
- **THEN** its owner SHALL observe Calling with a transmit event and the peer SHALL receive the INVITE.

### Requirement: INVITE request retransmission

While the INVITE client is Calling, Timer A SHALL drive UDP retransmission beginning at T1 and doubling each interval without a T2 cap. Retransmissions SHALL retain the original destination and request identity. A reliable connection SHALL carry one initial INVITE without timer-driven request repetition. See RFC 3261 §17.1.1.2.

#### Scenario: Compare UDP and TCP before a response

- **GIVEN** silent UDP and TCP peers and a Calling timeout longer than the first four retransmission intervals
- **WHEN** the endpoint processes the outstanding transactions through those intervals
- **THEN** UDP SHALL repeat at intervals T1, 2 × T1, 4 × T1 and 8 × T1 even if an interval exceeds T2, with unchanged destination, Request-URI, Via, Call-ID and CSeq
- **AND** TCP SHALL send only the initial INVITE.

### Requirement: Client provisional delivery

The first matching provisional response in Calling SHALL enter Proceeding and stop timer-driven INVITE retransmission. The client SHALL deliver ordinary matching provisional responses in Calling or Proceeding to its transaction user. For 100 and 180 in the verified serial notification profile, the response callback SHALL observe Proceeding and precede the corresponding state notification.

#### Scenario: Deliver two provisional responses

- **WHEN** a single poller processes a matching 100 followed by 180 before a final
- **THEN** the owner SHALL observe each response before its state notification, first Calling to Proceeding and then Proceeding to Proceeding
- **AND** no timer-driven INVITE repeat SHALL occur after the first response.

#### Scenario: Receive 183 as the first provisional

- **GIVEN** an ordinary INVITE in Calling
- **WHEN** a matching 183 arrives before any other response
- **THEN** the client SHALL deliver 183 to its transaction user, enter Proceeding and stop timer-driven INVITE retransmission.

### Requirement: Client Calling deadline

The INVITE client SHALL apply Timer B from its initial send on UDP and TCP. Expiry in Calling SHALL notify the owner of local timeout with status 408 and lead to cleanup without a response callback or generated SIP message. The Calling deadline SHALL NOT terminate an INVITE that has entered Proceeding.

#### Scenario: Compare silence with a provisional response

- **WHEN** one INVITE receives no response by Timer B and another receives a matching 180 before B with no final or separate deadline
- **THEN** the silent transaction SHALL report timer-caused local 408 and terminate
- **AND** the transaction that received 180 SHALL remain Proceeding after the original Calling deadline.

### Requirement: Stop INVITE periodic retransmission

The caller SHALL be able to stop periodic INVITE retransmission while Calling without terminating the transaction or clearing its existing timeout. Stopping repeats SHALL NOT send CANCEL.

#### Scenario: Stop repeating before a response

- **GIVEN** an active UDP INVITE in Calling after its first transmission
- **WHEN** the caller stops automatic retransmission and the peer remains silent
- **THEN** no further INVITE or CANCEL SHALL be sent and the transaction SHALL report local timeout at the original deadline, subject to polling.

### Requirement: Additional INVITE client deadline

Before a final, the INVITE client SHALL support a caller-set positive termination delay in Proceeding. If it expires first, it SHALL report timer-caused local 408 and terminate without emitting a SIP message. A matching final processed first SHALL follow its ordinary response and cleanup path without a later timeout from this control.

#### Scenario: Compare expiry with an intervening 486

- **GIVEN** two independent Proceeding INVITEs with the same caller-set deadline
- **WHEN** one receives no final and the other processes a 486 before that deadline
- **THEN** the first SHALL terminate with local 408
- **AND** the other SHALL send a transaction ACK and retain 486 through ordinary completed-state cleanup.

### Requirement: Client non-success final delivery

The first matching 300–699 response in Calling or Proceeding SHALL enter Completed and be delivered to the transaction user. In serial dispatch, the response callback SHALL already observe Completed and run before the corresponding receive-caused state notification. See RFC 6026 §8.4.

#### Scenario: Receive a 486 after 180

- **WHEN** the client processes the first matching 486 after a provisional
- **THEN** its owner SHALL receive one final response callback observing Completed, followed by the corresponding state notification.

### Requirement: Transaction ACK transmission

A first matching 300–699 final processed in Calling or Proceeding SHALL cause the client transaction to send ACK to the original destination address, port and transport. A matching repeat of that failure during Completed SHALL resend the transaction ACK without delivering another response callback or extending Timer D. See RFC 6026 §8.4.

#### Scenario: Acknowledge the first failure and its UDP repeat

- **WHEN** the client processes a matching 486 and a repeat of that response before D expires
- **THEN** the original peer SHALL receive one ACK for each response and the owner SHALL receive the final once.

#### Scenario: Acknowledge a final on reliable transport

- **WHEN** the client processes the first matching 486 on its open TCP connection
- **THEN** it SHALL send the transaction ACK on that connection.

### Requirement: Derive a non-success transaction ACK

Preparing a transaction ACK from the sent INVITE and matching 300–699 final SHALL preserve the INVITE Request-URI, From, Call-ID, numeric CSeq, ordered Route values and exactly its top Via. The result SHALL take To from the final and use ACK in the request line and CSeq. See RFC 3261 §17.1.1.3.

#### Scenario: Use the tagged To from a 486

- **GIVEN** an untagged outbound INVITE and a matching 486 with a To tag
- **WHEN** the caller prepares the transaction ACK
- **THEN** the ACK SHALL retain the INVITE transaction identity and route order and carry the final response's tagged To.

### Requirement: Wire ACK credentials

A transmitted non-success transaction ACK SHALL duplicate the Authorization and Proxy-Authorization values sent on the original INVITE, as required by RFC 3261 §22.1.

#### Scenario: Acknowledge an authenticated INVITE

- **GIVEN** a sent INVITE carrying both Authorization and Proxy-Authorization
- **WHEN** the transaction sends ACK on a matching 486
- **THEN** the ACK received by the original peer SHALL carry both sets of original credentials.

### Requirement: Client failure retention

Timer D SHALL retain a completed UDP INVITE client for at least 32 seconds in the RFC 6026 §8.4 profile. It SHALL have zero protocol wait over reliable transport. Polling through expiry SHALL notify Terminated followed by Destroyed with the final status retained.

#### Scenario: Clean up completed UDP and TCP clients

- **GIVEN** normal 486 finals on UDP and TCP in the standards profile
- **WHEN** the endpoint processes cleanup timers
- **THEN** TCP SHALL be eligible for cleanup immediately and UDP SHALL remain Completed for at least 32 seconds.

### Requirement: Configured INVITE deadline profile

In the independently configured timer profile, Timer B and Timer H SHALL use the configured transaction timeout, TD, and the UDP Timer D wait SHALL follow TD. B is measured from initial send and D and H from their respective entry into Completed. This configuration is separate from the nominal values of B and H at 64 × T1 and the standards minimum for D.

#### Scenario: Shorten independent test timers

- **GIVEN** T1 of 50 ms and TD of 720 ms in the configured timer profile
- **WHEN** a silent client remains Calling, a UDP client completes on a failure, and a server sends a failure without receiving ACK
- **THEN** the three deadlines SHALL each use 720 ms from their respective starting event, subject to endpoint polling.

### Requirement: INVITE server initialization

Direct creation for an initial valid INVITE SHALL expose Null. Feeding the received request SHALL notify the owner synchronously of Trying. A matching UDP INVITE retransmission in Trying before a supplied response SHALL cause no additional request delivery, state event or wire response in this direct API profile.

#### Scenario: Receive an initial INVITE with no supplied response

- **WHEN** the owner creates and feeds a transaction and a matching UDP retransmission arrives before any response
- **THEN** the initial feed SHALL notify Trying and the retransmission SHALL have no additional observable delivery or reply.

### Requirement: Wire INVITE Trying response

The responding SIP element SHALL send 100 Trying for an initial INVITE unless it knows the transaction user will produce a response within 200 ms, as provided by RFC 3261 §17.2.1. A guaranteed response within that interval makes 100 optional.

#### Scenario: No early response is assured

- **GIVEN** a responding element that cannot assure a transaction-user response within 200 ms
- **WHEN** it processes a new initial INVITE under the ordinary server role
- **THEN** it SHALL send 100 Trying.

### Requirement: Server provisional delivery and replay

An INVITE server transaction SHALL send ordinary provisional responses supplied by its user while awaiting a final. In the direct profile, its first supplied provisional SHALL enter Proceeding. For the verified serial 100 and 180 sends, the owner SHALL receive transmit notifications. A later provisional SHALL replace the replayable response. A matching UDP retransmission in Proceeding SHALL replay the latest response without redelivery or a new state event.

#### Scenario: Replay 180 after 100

- **WHEN** the server sends 100 then 180 and the peer repeats the matching INVITE
- **THEN** the owner SHALL observe the two explicit sends and the repeat SHALL receive the 180 without additional delivery or state notification.

#### Scenario: Send a supplied early provisional without 100

- **GIVEN** a server that knows its transaction user will respond within 200 ms
- **WHEN** the owner supplies 183 as the first response
- **THEN** the server transaction SHALL forward 183 and proceed without requiring a preceding 100.

### Requirement: Server non-success final submission

The first supplied 300–699 final from Trying or Proceeding SHALL be sent and enter Completed with a transmit notification. A matching UDP INVITE retransmission while Completed SHALL replay that final without redelivering the request. See RFC 3261 §17.2.1 and RFC 6026 §§8.5–8.7.

#### Scenario: Submit a failure before or after a provisional

- **WHEN** one server sends 486 from Trying and another sends 486 from Proceeding
- **THEN** both SHALL enter Completed on transmission
- **AND** a later matching UDP retransmission within Completed SHALL receive the 486 without application redelivery.

### Requirement: Server failure retransmission

While Completed and awaiting ACK, an INVITE server using UDP SHALL retransmit the non-success final after T1 and double successive Timer G intervals up to T2. A reliable transport SHALL have no Timer G retransmission.

#### Scenario: Compare unacknowledged failure responses

- **GIVEN** independent UDP and TCP servers that send 486 and receive no more requests
- **WHEN** both remain Completed through several UDP repeat deadlines
- **THEN** UDP SHALL retransmit the 486 with the capped backoff and TCP SHALL send no periodic copy.

### Requirement: Non-success acknowledgement matching

For an INVITE transaction with a magic-cookie Via branch, an incoming transaction ACK SHALL match using the top Via branch and sent-by and by treating its ACK method as INVITE. A different branch or sent-by SHALL miss this transaction, as specified by RFC 3261 §17.2.3.

#### Scenario: Select the original INVITE transaction

- **GIVEN** two ordinary active INVITE transactions on the same hop with distinct branches
- **WHEN** an ACK to a final matches the top Via branch and sent-by of one transaction
- **THEN** it SHALL match that INVITE despite its ACK method and SHALL leave the other transaction unconfirmed.

### Requirement: Server acknowledgement of a non-success final

A matching transaction ACK in Completed SHALL enter Confirmed, stop periodic failure retransmission and notify the owner with a receive event. The transaction SHALL absorb the ACK without ordinary request delivery. Matching duplicate ACKs before cleanup SHALL cause no state notification or response.

#### Scenario: Receive the original ACK and its repeat

- **WHEN** a UDP server in Completed receives the ACK to its 486 and then a matching duplicate before cleanup
- **THEN** the owner SHALL observe one transition to Confirmed, response repeats SHALL cease, and neither ACK SHALL reach the ordinary request hook.

### Requirement: Server confirmation retention

From confirmation, Timer I SHALL use T4 on UDP and zero protocol wait on reliable transport. Polling SHALL notify Terminated and Destroyed with the original final status. See RFC 3261 §17.2.1.

#### Scenario: Confirm a 486 on UDP and TCP

- **WHEN** each server receives its matching ACK and the endpoint polls through cleanup
- **THEN** UDP SHALL retain Confirmed until T4 and TCP SHALL be immediately eligible for cleanup
- **AND** both SHALL retain the original 486 status through the terminal notifications.

### Requirement: Server failure acknowledgement deadline

On sending a non-success final, the server SHALL start Timer H on both UDP and reliable transport. The nominal standard duration is 64 × T1 under RFC 3261 §17.2.1. If no matching ACK arrives before H expires, the transaction SHALL terminate with a local failure notification. In the configured profile the observed local status SHALL be 408 without a generated wire 408.

#### Scenario: Receive no ACK

- **WHEN** a server sends 486 and H expires while it remains Completed
- **THEN** the owner SHALL observe timer-caused failure and subsequent cleanup, with no wire 408.

### Requirement: Successful INVITE client retention

Under RFC 6026 §§7.2 and 8.4, the first matched 2xx in Calling or Proceeding SHALL enter Accepted for 64 × T1 on UDP and reliable transport. The transaction SHALL deliver that response and each later matching 2xx before the original Timer M deadline to the transaction user. It SHALL NOT generate a transaction ACK for those responses.

#### Scenario: Deliver retransmitted and forked successes

- **GIVEN** a client has entered Accepted on a 200
- **WHEN** a matching repeat and another matching 200 with a different To tag arrive before M expires
- **THEN** the owner SHALL receive both responses while the transaction remains Accepted with its original deadline
- **AND** the transaction itself SHALL generate no ACK.

#### Scenario: Expire client Accepted

- **WHEN** the endpoint processes Timer M at its original deadline
- **THEN** the transaction SHALL terminate and end matching eligibility.

### Requirement: Successful INVITE server retention

Under RFC 6026 §§7.1 and 8.7, sending the first supplied 2xx SHALL establish Accepted with Timer L of 64 × T1 on UDP and reliable transport. The server transaction SHALL absorb matching INVITE retransmissions without redelivery, preserve its original deadline and terminate on L expiry.

#### Scenario: Repeat an INVITE before L expires

- **GIVEN** a server transaction has sent 200 and entered Accepted
- **WHEN** a matching INVITE retransmission arrives while L is pending
- **THEN** the original transaction SHALL absorb it without redelivering it or restarting L.

### Requirement: Successful response handoff

In Accepted, the INVITE server transaction SHALL pass further transaction-user supplied 2xx responses to transport and pass an ACK reaching it to the transaction user. It SHALL NOT periodically generate successful-response retransmissions. Successful-response reliability and ACK handling belong to the user-agent cores under RFC 3261 §§13.2.2.4 and 13.3.1.4 and RFC 6026 §8.7.

#### Scenario: Handle owner-supplied repeats and a successful ACK

- **GIVEN** a successful INVITE server transaction in Accepted
- **WHEN** its owner supplies a repeat 200 and the server receives the corresponding successful ACK
- **THEN** the supplied response SHALL reach transport and the ACK SHALL reach the owner
- **AND** the transaction SHALL generate no periodic 200 on its own.

### Requirement: Derive CANCEL from the original INVITE

Preparing CANCEL SHALL preserve the original INVITE Request-URI, From, To, Call-ID, numeric CSeq, ordered Route values and top Via as the single Via. It SHALL use CANCEL in the request line and CSeq and omit Require and Proxy-Require, per RFC 3261 §9.1.

#### Scenario: Derive CANCEL after a tagged provisional

- **GIVEN** an original untagged INVITE with Require and Proxy-Require and a provisional with a To tag
- **WHEN** the caller prepares CANCEL for that INVITE
- **THEN** the resulting CANCEL SHALL preserve the original untagged To, branch and CSeq number and contain neither Require nor Proxy-Require.

### Requirement: Derived request ownership

Successful preparation of CANCEL or a non-success transaction ACK SHALL yield one caller-owned transmit reference to a separate message without an implicit send. The prepared message SHALL keep its copied request fields independently of the source contexts and SHALL start without an inherited Contact or body. Under default endpoint settings it SHALL supply initial Max-Forwards of 70.

#### Scenario: Release constructor inputs after preparation

- **WHEN** the caller prepares CANCEL and non-success ACK and releases the original request and final-response storage
- **THEN** the derived messages SHALL remain usable through their owned references with preserved identity and no inherited Contact or body
- **AND** preparation alone SHALL send neither request.

### Requirement: CANCEL transport and send timing

A CANCEL derived after a send to a single resolved UDP destination SHALL retain the chosen address, port and transport. A UAC transmitting CANCEL SHALL use the original INVITE destination and a separate transaction. It MUST wait for a provisional response and SHOULD avoid sending after a final, per RFC 3261 §9.1.

#### Scenario: Send CANCEL after a provisional response

- **GIVEN** the original INVITE was sent to one UDP destination and received a provisional
- **WHEN** the caller submits its derived CANCEL
- **THEN** a separate CANCEL transaction SHALL send to the same address, port and transport.

### Requirement: CANCEL association to an INVITE

An ordinary received CANCEL using the same top Via branch, sent-by and CSeq number as the target INVITE SHALL identify the live target when looked up as INVITE. The method-sensitive CANCEL lookup SHALL identify only the separate CANCEL transaction once registered. See RFC 3261 §§9.2, 17.1.3 and 17.2.3.

#### Scenario: Find the target and the independent cancellation

- **WHEN** a matching CANCEL arrives for a live INVITE and the caller registers the separate server CANCEL transaction
- **THEN** the INVITE lookup SHALL identify the existing INVITE and the CANCEL lookup SHALL identify the separately registered CANCEL.

### Requirement: CANCEL wire outcomes

Under RFC 3261 §9.2, a UAS SHALL answer CANCEL with 200 when the target transaction exists, SHOULD answer 481 when no target exists and SHOULD promptly send 487 to an INVITE that is still pending when cancelled. The responses to CANCEL and the original INVITE SHOULD use the same To tag. A prior INVITE final SHALL remain unaffected. The 200 response to CANCEL SHALL NOT itself complete INVITE.

#### Scenario: Cancel a pending INVITE

- **GIVEN** a matching CANCEL for an INVITE in Proceeding, with the 200 to CANCEL processed before any INVITE final
- **WHEN** the UAC processes the CANCEL 200, then processes the INVITE 487
- **THEN** the 200 with CSeq CANCEL SHALL complete CANCEL while INVITE still awaits its own final
- **AND** the 487 with CSeq INVITE SHALL complete the INVITE response exchange and elicit the transaction ACK.

#### Scenario: Cancel after the target already sent a final

- **WHEN** a CANCEL matches an INVITE transaction that has sent a final
- **THEN** the UAS SHALL answer CANCEL with 200 while leaving the INVITE outcome unchanged.

### Requirement: Client waiting for an INVITE final after CANCEL

If a cancelling UAC has received no final response to the original INVITE within 64 × T1 after sending CANCEL, it SHOULD consider the INVITE transaction cancelled and SHOULD retire the client transaction under RFC 3261 §9.1. The UAC SHALL treat this policy deadline separately from Timer B and the CANCEL transaction deadline.

#### Scenario: Finish cancellation after an unanswered INVITE

- **GIVEN** a UAC sent CANCEL after a provisional, received a final response to CANCEL, and still has no INVITE final after 64 × T1
- **WHEN** its cancellation policy processes that deadline
- **THEN** it SHOULD mark the original operation cancelled and retire the original client transaction.

### Requirement: CANCEL transaction boundary

The independent CANCEL exchange SHALL follow the non-INVITE transaction contract, including completed-response replay on matching UDP duplicates and the RFC 4320 wire rules. The UAS MUST NOT challenge ACK or CANCEL under RFC 3261 §22.1.

#### Scenario: Repeat CANCEL after its final response

- **GIVEN** a CANCEL transaction has sent 200 and remains Completed on UDP
- **WHEN** a matching CANCEL retransmission arrives
- **THEN** the server SHALL replay the CANCEL 200 without application redelivery or generating an authentication challenge.
