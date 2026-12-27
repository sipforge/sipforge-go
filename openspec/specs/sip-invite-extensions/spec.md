# sip-invite-extensions Specification

## Purpose
Define negotiated SIP INVITE extension behavior for reliable provisional progress and its independent acknowledgments and media exchanges.

## Requirements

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

### Requirement: Configure session timer support and intervals

A session SHALL select disabled, supported, required or supported local fallback policy on an enabled service. The default minimum and proposal SHALL be 90 and 1800 seconds, and the default refresher SHALL be open. A configured minimum below 90, a proposal below the effective minimum or an interval unrepresentable in whole seconds SHALL be rejected.

#### Scenario: Compare defaults and invalid settings

- **WHEN** an enabled session selects implicit interval settings or explicitly configures 90 and 1800 seconds
- **THEN** the sessions SHALL originate equivalent timer proposals
- **AND** configuration SHALL reject an 89-second minimum or a smaller proposal than the effective minimum

### Requirement: Advertise and verify session timer support

A supporting requester SHALL advertise timer in Supported except on ACK. Initial proposals SHALL include Min-SE and Session-Expires. Required proposals SHALL also include Require timer. Verification SHALL support an unsent 421 with Require timer for missing required peer support and an unsent 420 with Unsupported timer when the local session cannot honor a peer requirement.

#### Scenario: Verify a required profile

- **WHEN** a required requester prepares an initial INVITE and a requiring verifier receives a separate initial INVITE missing the timer capability
- **THEN** the request SHALL carry its minimum, proposal, Supported and Require
- **AND** verification SHALL be able to prepare 421 without creating a session

### Requirement: Interpret timer fields and select the refresher

Session-Expires and compact x SHALL convey one decimal interval and an optional requester or responder refresher. Min-SE SHALL default to 90 seconds on requests and SHALL appear only in 422 responses. Success SHALL specify one eligible refresher without increasing an offered interval. An unsupported requester SHALL leave only the responder eligible.

#### Scenario: Accept compact and open proposals

- **WHEN** a supporting peer proposes an eligible interval using x without a refresher
- **THEN** a default accepting response SHALL use that interval and select requester
- **AND** success SHALL require timer when the requester is selected

#### Scenario: Change the direction of refresh

- **WHEN** the original responder becomes the requester of a refresh
- **THEN** a successful negotiation selecting uac SHALL select that endpoint

### Requirement: Handle optional or incomplete timer success

An initial valid success missing the refresher SHALL select the requester. A successful response without Session-Expires SHALL deactivate expiration in optional profiles. On initial success only, local fallback SHALL schedule maintenance from the sent proposal. A malformed timer result SHALL preserve the previous deadline and the ordinary session transaction obligations.

#### Scenario: Compare optional support and fallback

- **WHEN** an optional client and a fallback client each establish without Session-Expires
- **THEN** only the fallback client SHALL schedule maintenance

#### Scenario: Deactivate on a later refresh

- **WHEN** a subsequent optional refresh succeeds without Session-Expires
- **THEN** cancellation of expiration SHALL leave the session established

### Requirement: Reject and correct a low interval on an initial invitation

The initial responder SHALL offer an unsent 422 with the acceptable Min-SE when the first response preparation detects a proposal below policy. A qualifying 422 SHALL be acknowledged and cause at most one fresh initial attempt with corrected fields, the same Call-ID, untagged To, a fresh From tag and higher CSeq. A second 422 SHALL terminate the use with cause 422.

#### Scenario: Handle interval correction before establishment

- **WHEN** the peer requires a higher minimum on the first attempt
- **THEN** the initial failure SHALL receive its ordinary ACK
- **AND** the retry SHALL use fresh transaction identity and corrected intervals
- **AND** success SHALL follow normal ACK lifecycle or another 422 SHALL end the session

### Requirement: Maintain learned minimums for the correct dialog

Initial interval correction SHALL use 422 feedback with the same Call-ID. An established dialog SHALL use the highest minimum from its own valid 422 feedback and incoming refresh Min-SE. A scheduled UPDATE receiving a qualifying higher 422 SHALL retry once without waiting for the next refresh period. The retry SHALL carry the corrected minimum and compliant proposal on the same dialog with higher CSeq.

#### Scenario: Correct and retain a negotiated minimum

- **WHEN** a scheduled UPDATE receives 422 with Min-SE 120 and a later peer refresh supplies Min-SE 150
- **THEN** the immediate retry SHALL use at least 120 and later refreshes SHALL use at least 150
- **AND** unrelated dialogs SHALL retain their independent minimums

### Requirement: Anchor session expiration to successful refresh

The timer SHALL belong to the negotiated dialog and use the exact receipt or successful transmission of a qualifying INVITE or UPDATE response. A pending attempt, duplicate or non-success SHALL leave the previous deadline unchanged. A successful refresh carrying a negotiated interval SHALL rearm according to its latest interval and role.

#### Scenario: Anchor a received peer refresh

- **WHEN** a peer refresh succeeds 20 seconds after the last result
- **THEN** the responder SHALL measure the new interval from its response transmission without reconfirming the session

### Requirement: Select and emit scheduled refresh

A local refresher SHOULD send at about half the active interval. The operation SHALL use bodyless UPDATE with known peer support or offered re-INVITE with the unchanged full active description otherwise. Requests SHALL maintain applicable policy and Min-SE and express the current role relative to their exchange. Success SHALL use ordinary transaction notification, with offered media results delivered separately.

#### Scenario: Compare negotiated method support

- **WHEN** refresh becomes due for dialogs with and without known peer UPDATE support
- **THEN** the supported dialog SHALL use bodyless UPDATE and the other SHALL send the unchanged SDP in re-INVITE
- **AND** only re-INVITE SHALL need ACK and neither SHALL repeat Confirmed

### Requirement: Terminate on session timer loss

When a remote refresher fails to refresh, the local endpoint SHOULD send BYE at the interval minus the lesser of 32 seconds and one third of the interval. A local hard expiration, refresh timeout or received 408 or 481 SHALL end the affected dialog once and send BYE with the corresponding SIP Reason.

#### Scenario: Time out the remote or local refresh

- **WHEN** the remote refresher misses its deadline or the local scheduled refresh times out
- **THEN** the endpoint SHALL use ordinary BYE and report one Disconnected event with cause 408

### Requirement: Stop session maintenance independently

An application SHALL be able to stop session timer activity while the dialog remains established. Termination SHALL release outstanding timer activity without cancelling independent transaction duties. A stale completion SHALL not rearm stopped or disconnected maintenance.

#### Scenario: Stop refresh without ending the session

- **WHEN** the application stops maintenance and the old refresh deadline passes
- **THEN** the session SHALL remain Confirmed and send no new scheduled refresh
- **AND** a later peer BYE SHALL follow ordinary termination

### Requirement: Carry Pion SDP through timer-driven re-INVITE

A timer-driven re-INVITE without known peer UPDATE support SHALL convey a Pion-readable full offer and accept the supported full Pion answer in the refresh success. Unchanged ordinary SDP SHALL retain its origin and media semantics. Active trickling SHALL carry the local candidates already reported for the continuing generation and advance the origin version by one.

#### Scenario: Refresh a peer without advertised UPDATE

- **WHEN** the local refresher reaches its scheduled refresh and the peer accepts offered re-INVITE
- **THEN** the offer and answer SHALL retain full media semantics
- **AND** the refresh SHALL complete through its own ACK while the session remains confirmed

#### Scenario: Refresh with candidates reported by INFO

- **WHEN** the scheduled refresh occurs after additional local candidates have been reported
- **THEN** continuing media SHALL carry the reported candidates and the next origin version
- **AND** the refresh SHALL leave already delivered remote candidate effects intact
