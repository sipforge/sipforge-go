## ADDED Requirements

### Requirement: Scope Trickle INFO to eligible dialog branches

Eligibility SHALL require the branch's SIP option evidence, directional willingness and readiness. Allow INFO alone SHALL provide no eligibility. Reliable progress SHALL make the offerer eligible, while the answerer SHALL wait for matching PRACK. INFO SHALL leave SIP acknowledgment and full offer and answer obligations in force.

#### Scenario: An INFO arrives before PRACK

- **WHEN** an admissible INFO arrives while a reliable bodyless 183 is outstanding
- **THEN** the matching PRACK and the full SDP answer SHALL remain required
- **AND** other forks SHALL retain their independent eligibility

#### Scenario: Establish media from an offerless INVITE

- **WHEN** an offerless INVITE receives its first reliable non-failure response
- **THEN** it SHALL convey a full offer and consume the full answer in PRACK or ACK

### Requirement: Confirm early readiness after unreliable progress

Upon tagged unreliable progress to an offered INVITE, the offerer SHALL immediately confirm with its initial candidate list. The answerer SHALL repeat the provisional response from T1 with doubled intervals until the corresponding in-dialog request or final response. The final success SHALL repeat an unreliable answer unchanged unless the reliable exchange completed.

#### Scenario: Confirm an early dialog with empty initial candidates

- **WHEN** the tagged provisional response arrives before the offerer gathers a candidate
- **THEN** the offerer SHALL send the confirming fragment without waiting for gathering
- **AND** the admitted in-dialog request SHALL stop the matching unreliable replay

#### Scenario: Preserve previously delivered candidates

- **WHEN** the final success repeats an earlier answer after candidate INFO
- **THEN** the repeated answer SHALL leave previously applied candidate effects intact

### Requirement: Carry application INFO using ordinary transactions

The INVITE usage SHALL expose in-dialog INFO preparation with explicit headers and a counted body, receiving disposition and final transaction outcome. A matching retransmission SHALL use normal response replay without repeating application delivery. INFO SHALL leave the dialog target unchanged.

#### Scenario: Deliver an ordinary application payload

- **WHEN** the application sends INFO containing its own headers and body
- **THEN** the receiver SHALL see the exact branch and contents and the sender SHALL observe its own final

### Requirement: Frame and acknowledge the Trickle ICE package

Trickle ICE INFO SHALL carry a single trickle-ice Info-Package token without parameters or Recv-Info, and application/trickle-ice-sdpfrag with Info-Package disposition. A valid eligible fragment SHALL receive 200 independently of external ICE processing. If the receiver has not announced willingness it SHALL send 469 with the current set, including an empty field when needed. An unsuitable MIME type SHOULD receive 415. The response SHALL carry no package body.

#### Scenario: Reject an unannounced package without ending the dialog

- **WHEN** the peer sends the package after local withdrawal
- **THEN** the SIP transaction SHALL return 469 with the current set and the dialog SHALL remain usable

### Requirement: Carry scoped candidate fragment attributes

A fragment SHALL consist of CRLF-delimited fragment attributes and pseudo media lines without full SDP session headers. The encoded candidate list SHALL follow its MID. Section identity SHALL derive from MID independently of order. When media data is unknown the pseudo line SHALL use audio, port 9, RTP/AVP and one format 0. Unknown extensions and pseudo media data SHALL leave existing negotiation intact.

#### Scenario: Report the second media stream independently

- **WHEN** a fragment describes media IDs in reverse order or supplies only the second media ID
- **THEN** each report SHALL apply to the existing media section identified by its MID

### Requirement: Apply fragments only to existing ICE generations

A fragment SHALL convey both ICE credentials at its applicable scope, reflecting media-level overrides. Stale credentials and unknown media IDs SHALL have no candidate or completion effect. Full descriptions SHALL select the current generation.

#### Scenario: Receive a stale fragment after restart

- **WHEN** an INFO describes old credentials after a new generation becomes current
- **THEN** neither candidate nor completion effects SHALL apply

### Requirement: Deliver cumulative candidates and completion in order

A same-generation report SHALL include previous ordered candidates before additions. The receiver SHALL suppress duplicates by IP, port, transport and component within the branch, generation and MID, including candidates from full SDP. Newly received candidates SHALL be delivered in received order. A valueless completion marker SHALL close the current scope until restart.

#### Scenario: Add candidates and close the generation

- **WHEN** a cumulative report repeats data before two additions and an end-of-candidates marker
- **THEN** the additions SHALL be delivered once, in received order, before closing the scope

### Requirement: Serialize and aggregate candidate reports

Each ICE agent SHALL have at most one Trickle ICE INFO transaction pending. Additional candidates gathered during pending UDP INFO SHALL aggregate into the next cumulative report under ordinary transaction timing.

#### Scenario: Gather during a pending transaction

- **WHEN** two additions arrive while INFO awaits its final response
- **THEN** the next admitted report SHALL include both additions in order

### Requirement: Preserve reported candidates in later full descriptions

A later full offer or answer during trickling SHALL include previously reported local candidates for the same generation. An updated offer SHALL advance its origin session version by one. The repeated provisional answer contract SHALL continue to apply.

#### Scenario: Update full SDP without changing ICE credentials

- **WHEN** another full offer is sent for a generation with previously reported candidates
- **THEN** it SHALL include those candidates and advance the origin version
