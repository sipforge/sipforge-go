# Spec Delta

## Purpose

Define negotiated SIP INVITE extension behavior for reliable provisional progress and its independent acknowledgments and media exchanges.

## ADDED Requirements

### Requirement: Negotiate reliable INVITE progress

Enabling reliable progress SHALL advertise Supported 100rel and Allow PRACK at the endpoint. Disabled, supporting and requiring sessions SHALL prepare their own capability fields. Unsupported peer requirements SHALL produce 420 with Unsupported. An unsatisfied local requirement SHALL produce 421 with Require: 100rel.

#### Scenario: Initialize and select a policy

- **WHEN** endpoint support is enabled and each session prepares an initial INVITE
- **THEN** a disabled session SHALL omit 100rel and PRACK, a supporting session SHALL advertise both and a requiring session SHALL additionally require 100rel

#### Scenario: Verify without opening a session

- **WHEN** a disabled server verifies a peer requirement or a requiring server verifies a request without Supported 100rel
- **THEN** verification SHALL prepare 420 with Unsupported or 421 with Require respectively

### Requirement: Number negotiated provisional responses

Eligible INVITE responses 101–199 SHALL carry Require: 100rel and RSeq when the peer requires reliability or a requiring local policy has verified peer support. A successively admitted reliable response SHALL increase RSeq by one. The first RSeq SHALL be in 1 through 2147483647. RSeq SHALL never wrap.

#### Scenario: Choose reliable and ordinary progress

- **WHEN** a supporting server sends 100 then 183 to a supporting peer that requires reliability
- **THEN** the 100 SHALL have neither reliability field and the 183 SHALL have both and identify its dialog
- **AND** peers that only support reliability SHALL receive ordinary progress under a support-only policy

### Requirement: Serialize and repeat reliable progress

The sender SHALL accept a later reliable provisional for deferred transmission while one awaits PRACK. Repeat the outstanding response at T1 with each subsequent interval doubled until exact matching PRACK or 64 × T1. Send 504 when that deadline expires while INVITE still awaits a final, subject to the executed modification case below.

#### Scenario: Queue, acknowledge and time out

- **WHEN** a second reliable provisional is submitted while the first is outstanding
- **THEN** it SHALL remain off wire until the first is acknowledged
- **AND** a missing acknowledgment at the deadline SHALL stop repetition and terminate the pending INVITE with 504

#### Scenario: Preserve an applied re-INVITE change

- **WHEN** a later bodyless reliable provisional expires after that re-INVITE has executed a completed reliable offer and answer
- **THEN** repetition SHALL stop and INVITE success SHALL preserve the applied descriptions

### Requirement: Send independent in-order PRACK

The client SHALL acknowledge only tagged, valid, negotiated 101–199 responses in RSeq order on the matching INVITE branch. PRACK SHALL use dialog routing, its own CSeq and branch, and the complete RAck tuple. A repeated or stale RSeq SHALL create no new PRACK. Ahead-of-sequence progress SHALL remain deferred until the gap closes.

#### Scenario: Receive a gap and duplicate

- **WHEN** the client has acknowledged 300 and receives 300, 302 and then 301
- **THEN** only 301 and the subsequent in-order 302 SHALL create new PRACK transactions
- **AND** an ordinary provisional carrying only RSeq SHALL create no PRACK

### Requirement: Correlate and settle PRACK

The server SHALL identify reliable progress by exact dialog and RAck including the case-sensitive INVITE method. Matching bodyless PRACK SHALL receive 200. Missing RAck SHALL receive 400. A valid unmatched or freshly repeated tuple SHALL receive 481. The PRACK transaction SHALL retain its own response for transport retransmission and produce no ACK.

#### Scenario: Distinguish stale acknowledgments from retransmission

- **WHEN** a matching PRACK succeeds, retransmits unchanged and is repeated on a fresh transaction
- **THEN** the original transaction SHALL replay 200 and the new acknowledgment SHALL receive 481
- **AND** invalid RAck SHALL leave any other outstanding progress intact

### Requirement: Gate INVITE success and stop progress after a final

INVITE success SHALL wait for acknowledgment of reliable progress that carries session SDP. Bodyless progress MAY be followed by immediate success. Any final SHALL stop reliable provisional repeat and subsequent progress, while an outstanding exact PRACK remains independently answerable. CANCEL SHALL retain its ordinary success and INVITE 487 behavior.

#### Scenario: Submit INVITE success during outstanding progress

- **WHEN** a successful INVITE final follows outstanding reliable progress with SDP
- **THEN** it SHALL wait for matching admissible PRACK and its eventual success SHALL require INVITE ACK
- **AND** a matching PRACK for bodyless progress SHALL remain valid after INVITE success and ACK

### Requirement: Resolve the INVITE offer in reliable progress

A reliable response MAY carry the full answer to an INVITE offer. The answer SHALL agree with a compatible ordinary preview. Matching PRACK MAY be bodyless. If an INVITE was offerless, the first reliable provisional SHALL carry the full offer and the matching PRACK SHALL carry the answer.

#### Scenario: Carry full Pion SDP in the negotiated placement

- **WHEN** the peers exchange full SDP in reliable 183 or in its matching PRACK
- **THEN** both roles SHALL preserve origin, timing, connection scope, ordered media, formats, ports and direction in Pion-compatible documents

### Requirement: Answer a new offer in PRACK

The recipient SHALL accept an otherwise eligible new offer in the PRACK acknowledging a reliable answer when no offer is unanswered. PRACK success SHALL include the supplied acceptable full answer.

#### Scenario: Apply a second exchange without finalizing INVITE

- **WHEN** matching PRACK supplies a distinct full offer with new origin version and media port
- **THEN** acceptance SHALL publish the negotiated descriptions and emit the full answer in PRACK 200
- **AND** the initial or modified INVITE exchange SHALL remain independent
