## ADDED Requirements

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
