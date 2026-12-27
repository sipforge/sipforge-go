## ADDED Requirements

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
