## ADDED Requirements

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
