# sip-invite-transactions Specification

## Purpose

Define how SIP INVITE transactions handle transmission, response delivery,
protocol timers and failure acknowledgement. The transaction user handles
acknowledgement of successful responses.

## Requirements

### Requirement: INVITE client admission and Calling timers

An INVITE client SHALL register in Null and enter Calling on accepted submission through its selected transport. Timer A SHALL repeat unchanged UDP INVITE wire bytes starting at T1 with uncapped interval doubling. Reliable transports SHALL send no periodic INVITE. Timer B SHALL expire an unanswered Calling transaction with a local 408.

#### Scenario: Call an unanswered peer

- **WHEN** accepted UDP and reliable INVITE requests receive no response
- **THEN** the UDP request SHALL repeat according to Timer A, the reliable request SHALL be transmitted once and the Calling timeout SHALL produce no SIP packet

### Requirement: INVITE client provisional delivery and timeout controls

A first matched provisional SHALL enter Proceeding and stop the Calling timers. Each matched provisional SHALL be offered to the response callback before the corresponding owner event. The caller SHALL be able to stop Calling retransmission without stopping Timer B and to set a positive Proceeding deadline before a final.

#### Scenario: Set a Proceeding deadline

- **WHEN** one Proceeding INVITE expires and another processes a matching final before its deadline
- **THEN** the first SHALL terminate with a local 408 and the second SHALL follow the matching final path

### Requirement: Non-success INVITE transaction acknowledgement

The first matched failure SHALL enter Completed and be offered once to the response callback before the owner event. A transaction ACK SHALL preserve the original wire Request-URI, From, Call-ID, CSeq number, top Via, ordered Route and credential fields. The ACK SHALL carry the failure's To and the ACK request and CSeq methods. The transaction SHALL send it on the original peer and transport.

#### Scenario: Acknowledge and replay a failure

- **WHEN** a matching 486 arrives and is repeated during Completed
- **THEN** each receipt SHALL result in an ACK with the original routing and credentials while only the first failure reaches the response callback

### Requirement: INVITE client failure retention

The client SHALL retain Completed for at least 32 seconds on UDP in the standard profile and SHALL have no protocol delay on a reliable transport. An explicitly configured client profile SHALL use TD for B and UDP D. Cleanup SHALL remove matching eligibility and retain the final status through Terminated and Destroyed notifications.

#### Scenario: Compare Completed retention

- **WHEN** UDP and reliable clients process a matching failure in the standards profile
- **THEN** the reliable client SHALL be eligible for immediate cleanup and UDP SHALL remain Completed for at least 32 seconds

### Requirement: INVITE client Accepted retention

The first matched success SHALL enter Accepted for 64 × T1 on UDP and reliable transports. Later matching successes SHALL use the same deadline. The client transaction SHALL deliver the original success and its forked or retransmitted successes before expiry. Success acknowledgement belongs to the transaction user.

#### Scenario: Deliver forked successes

- **WHEN** a client receives another matched 2xx before the original Accepted deadline
- **THEN** it SHALL publish the status and deliver the response without extending the deadline or generating a transaction ACK

### Requirement: INVITE server admission and initial Trying

An INVITE server SHALL register in Null and report Trying synchronously on the first feed. It SHALL send an automatic 100 unless the transaction user assures an early response. Before a provisional is sent, a matching repeated INVITE in Trying SHALL have no additional wire or owner effect.

#### Scenario: Choose the early response profile

- **WHEN** an ordinary server and a server with an early-response guarantee feed initial INVITEs
- **THEN** the ordinary server SHALL send 100 Trying and the guaranteed server SHALL be able to send 183 directly

### Requirement: INVITE server provisional and failure replay

A sent provisional SHALL enter or remain Proceeding and replace the replay. A sent non-success final SHALL enter Completed and arm H on all transports and G on UDP. An explicit matching INVITE retransmission SHALL replay the current response on the original flow. G SHALL periodically replay the failure with intervals doubled up to T2.

#### Scenario: Replay the latest response

- **WHEN** matching retransmissions reach a UDP or reliable server after 180 and after 486
- **THEN** they SHALL receive the respective latest response without additional owner delivery or a deadline reset

### Requirement: INVITE failure ACK matching and confirmation

For a magic-cookie Via, an ACK matching the original branch and sent-by with the INVITE transaction method SHALL confirm a Completed INVITE server. Confirmation SHALL stop G and H and report one receive event. Matching duplicates SHALL be suppressed. UDP SHALL retain Confirmed for T4 and reliable transports SHALL have no protocol wait. Termination and destruction SHALL retain the final status.

#### Scenario: Confirm a 486 and suppress a duplicate ACK

- **WHEN** a Completed UDP server receives a matching failure ACK and a repeat
- **THEN** it SHALL enter Confirmed once and SHALL send no further periodic failure response

### Requirement: INVITE server acknowledgement deadline

The standard Timer H SHALL be 64 × T1. In the configured INVITE profile, H SHALL use TD, as do the configured client B and UDP D. H expiry SHALL issue a local timeout with no wire 408. The configured profile SHALL report status 408 on expiry.

#### Scenario: Use independent configured deadlines

- **WHEN** INVITE clients and a server use configured TD and process their corresponding B, D and H deadlines
- **THEN** each SHALL expire at TD from its own protocol starting event

### Requirement: INVITE server Accepted retention and handoff

The first sent 2xx SHALL establish Accepted for 64 × T1 on UDP and reliable transports. The transaction SHALL absorb matching INVITE retransmissions, forward user-supplied 2xx and pass an ACK reaching Accepted to the transaction user. It SHALL preserve the original L deadline and SHALL generate no periodic success retransmission.

#### Scenario: Handle owner-supplied 2xx and its ACK

- **WHEN** the owner supplies another 2xx and the transaction receives the corresponding ACK during Accepted
- **THEN** the response SHALL reach transport and the ACK SHALL reach the owner without extending L

### Requirement: INVITE server transport failure retention

A local response transport failure SHALL be reported without removing the INVITE server transaction or advancing an existing protocol deadline.

#### Scenario: Fail an Accepted retransmission

- **WHEN** an owner-supplied success retransmission encounters a local transport failure
- **THEN** the server SHALL retain its Accepted state and original Timer L deadline

### Requirement: CANCEL materialization and ownership

A derived CANCEL SHALL preserve the transmitted INVITE's Request-URI, From, To, Call-ID, numeric CSeq, ordered Route values and single top Via value. It SHALL use CANCEL in the request line and CSeq, supply an initial Max-Forwards of 70 and omit inherited Contact, body, Require and Proxy-Require. The operation SHALL return one independently owned request without sending.

#### Scenario: Derive from the original after a tagged provisional

- **GIVEN** an untagged transmitted INVITE and a provisional with a To tag
- **WHEN** CANCEL is prepared and the original request storage is released
- **THEN** CANCEL SHALL preserve the original untagged To and remain independently usable with no packet emitted

### Requirement: CANCEL client admission and flow

The client SHALL admit a derived CANCEL only through its originating INVITE, after a matched provisional and before a final. It SHALL send through an independent non-INVITE client transaction using the INVITE's original transport and destination. Rejection SHALL leave the prepared request owned by the caller.

#### Scenario: Retry submission after provisional

- **WHEN** a caller attempts submission while Calling, then receives a provisional and resubmits
- **THEN** the first submission SHALL fail with no wire output and the second SHALL send on the original flow

### Requirement: CANCEL target association

The server SHALL associate a received CANCEL with a live INVITE matching top Via branch, sent-by and numeric CSeq. The separate CANCEL identity SHALL remain method-sensitive.

#### Scenario: Use two transaction keys

- **WHEN** the server registers CANCEL for a live INVITE
- **THEN** the target lookup SHALL identify the INVITE and the CANCEL key SHALL identify only the separate exchange

### Requirement: Server CANCEL outcomes and final response isolation

The server SHALL respond with 200 to a matching CANCEL or 481 when there is no target. A matching pending INVITE SHALL receive a 487 with the same To tag as the conforming CANCEL response when a tag is available. Responses SHALL preserve a tag already present in their own request. The CANCEL response SHALL leave a previously issued INVITE final intact.

#### Scenario: Receive CANCEL while proceeding

- **WHEN** a matching CANCEL arrives while INVITE still awaits its final
- **THEN** the server SHALL issue 200 for CANCEL and 487 for INVITE with a consistent To tag
- **AND** the 200 SHALL complete only CANCEL and the 487 SHALL elicit the INVITE failure ACK

#### Scenario: Receive CANCEL after the INVITE final

- **WHEN** CANCEL matches a live INVITE with a previously issued final
- **THEN** CANCEL SHALL receive 200 and the original outcome SHALL remain unchanged

### Requirement: Waiting for an INVITE final after CANCEL

After successfully transmitting CANCEL, the client SHALL maintain a separate deadline at 64 times the original INVITE transaction's T1. A matched INVITE final SHALL settle the original exchange. When the deadline arrives with no INVITE final, the INVITE SHALL retire with a local cancellation result and no SIP response generated by that timer.

#### Scenario: Complete CANCEL with no final to INVITE

- **WHEN** the INVITE is still pending at the cancellation deadline after CANCEL has already completed
- **THEN** the original INVITE SHALL retire as cancelled independently of Timer B and CANCEL's own timeout

### Requirement: Non-INVITE cancellation boundary

The CANCEL exchange SHALL follow the non-INVITE transaction wire and retention rules. A completed UDP CANCEL SHALL replay its last response to a matching repeat without a second owner delivery. The server SHALL send no authentication challenge for CANCEL.

#### Scenario: Replay a completed CANCEL

- **WHEN** a matching CANCEL arrives again during UDP completion retention
- **THEN** the original CANCEL final SHALL be replayed and the INVITE outcome SHALL remain unchanged
