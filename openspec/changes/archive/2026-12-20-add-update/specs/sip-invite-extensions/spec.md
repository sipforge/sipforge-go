## ADDED Requirements

### Requirement: Discover and send UPDATE on a live dialog

An enabled endpoint SHALL advertise Allow UPDATE on invitations and applicable progress and success. Local UPDATE SHALL require a live early or confirmed dialog and peer support from Allow. A missing Allow SHALL report unknown and a present Allow without UPDATE SHALL report unsupported. UPDATE SHALL use its own ordinary transaction.

#### Scenario: Consult the peer's advertisement

- **WHEN** an application prepares UPDATE for peers that advertise, omit or explicitly exclude UPDATE
- **THEN** only the peer that advertises UPDATE SHALL be eligible for origination

### Requirement: Offer and answer in UPDATE

An offered UPDATE SHALL carry full SDP and expect its own success to contain a compatible answer. An admissible peer offer SHALL be exposed to the application, which can accept with an answer in 200 or refuse with 488. A pending application decision SHALL be bounded. A failure or a success missing its answer SHALL preserve prior media.

#### Scenario: Negotiate or decline without confirming the dialog

- **WHEN** peers exchange full Pion SDP in UPDATE and its 200
- **THEN** the descriptions SHALL preserve negotiated origin, timing, media, ports, formats, connection and direction
- **AND** completion SHALL produce no ACK or additional INVITE state transition

#### Scenario: Answer cannot be supplied

- **WHEN** the application rejects the offer or prompt completion is unavailable
- **THEN** the server SHALL support 488 with an optional Warning or 504 and keep the active descriptions

### Requirement: Check the SDP origin version of an UPDATE offer

An offer with the same SDP origin and version SHALL remain eligible when its description is identical. A changed description reusing the origin version or an offer with a regressed version from that origin SHALL receive 488.

#### Scenario: Distinguish repeated media from an unversioned change

- **WHEN** an offered UPDATE repeats an active origin and version
- **THEN** an identical description SHALL remain answerable and a changed description SHALL be rejected before the offer callback

### Requirement: Eligibility and exclusion of offered UPDATE

An early offered UPDATE SHALL require an already completed reliable INVITE offer and answer and its matching PRACK. An ordinary preview SHALL leave the initial offer outstanding. An unanswered offer SHALL block a new local UPDATE or re-INVITE with an offer. An outgoing offerless re-INVITE SHALL reserve its delayed remote offer until resolved. A pending UPDATE offer SHALL prevent soliciting a competing delayed offer with a new outgoing re-INVITE.

#### Scenario: Move from preview to eligible reliable progress

- **WHEN** either early role receives only ordinary preview and then completes the applicable reliable offer, answer and PRACK
- **THEN** offered UPDATE SHALL be rejected before and allowed after the reliable exchange if no offer is outstanding

### Requirement: Incoming UPDATE overlap and glare

A distinct incoming UPDATE while another awaits its final SHALL receive 500 with randomized Retry-After from zero through ten seconds. Duplicate traffic SHALL use the original transaction. After this check, a bodyless request SHALL permit bodyless 200 despite an unrelated offer. An offered request SHALL receive 491 against an unanswered local offer or 500 with Retry-After against an unanswered remote offer.

#### Scenario: Reject overlap before inspecting an offer

- **WHEN** a retransmission and then a distinct UPDATE arrive while an earlier UPDATE awaits its final
- **THEN** the retransmission SHALL use the original transaction and the distinct request SHALL receive 500 with Retry-After
- **AND** the outstanding exchange SHALL remain independently answerable

#### Scenario: Cross a re-INVITE and local UPDATE offer

- **WHEN** an incoming offered re-INVITE crosses an outgoing offered UPDATE
- **THEN** the re-INVITE SHALL receive 491 without displacing the UPDATE

### Requirement: Settle UPDATE and retry once on request

An ordinary final SHALL settle only the associated UPDATE. Received 408 or 481 and client timeout SHALL terminate the affected dialog. A local timeout SHALL produce no wire 408. An elected 491 retry SHALL send a new transaction at most once in 10 ms units from 2.1 to 4 seconds for a Call-ID creator or zero to 2 seconds otherwise.

#### Scenario: Distinguish a terminal status and glare retry

- **WHEN** the UPDATE receives a terminal dialog-loss outcome or the application elects a 491 retry
- **THEN** the affected dialog SHALL end for loss, or the same still-desired operation SHALL retry once if the dialog remains eligible

### Requirement: Preserve UPDATE media and Contact through INVITE completion

An UPDATE and its success SHALL carry Contact and apply the dialog target-refresh contract. An INVITE or re-INVITE UAS that completed local Contact refresh by UPDATE before success SHALL send the updated Contact in that success. Once a reliable preliminary exchange was completed, redundant SDP in the INVITE success or ACK SHALL preserve a newer UPDATE result.

#### Scenario: Refresh an early dialog and then confirm

- **WHEN** UPDATE changes descriptions or Contact after the reliable INVITE exchange has completed
- **THEN** later INVITE confirmation SHALL keep the newer descriptions and advertised Contact
- **AND** bodyless UPDATE target refresh SHALL produce no media completion event
