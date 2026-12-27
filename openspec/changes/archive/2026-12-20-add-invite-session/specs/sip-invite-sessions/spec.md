## ADDED Requirements

### Requirement: Initial client session progress

A new client session SHALL associate with an existing initial dialog. Preparation SHALL leave the session in Null. Accepted initial INVITE submission SHALL establish Calling. An untagged 100 SHALL remain transaction progress, and tagged ordinary provisional progress for a matching branch SHALL make the session Early.

#### Scenario: Prepare then send an offered initial request

- **WHEN** a caller prepares and submits an initial INVITE
- **THEN** preparation SHALL leave Null and an accepted send SHALL publish Calling

#### Scenario: Trying and ringing

- **WHEN** a Calling session receives untagged 100 followed by tagged 180
- **THEN** Trying SHALL be visible as transaction progress and ringing SHALL publish Early

### Requirement: Client INVITE success and ACK replay

An initial 2xx SHALL establish Connecting for its successful dialog. The session SHALL submit the matching ACK or offer delegated handling. Only successful ACK submission SHALL establish Confirmed. Matching repeated successes SHALL replay the submitted ACK with the same answer and shall not reconfirm the session or request delegation a second time after submission.

#### Scenario: Accept with automatic or delegated acknowledgement

- **WHEN** the session receives a matching initial 2xx and either automatically submits or delegates the ACK
- **THEN** it SHALL publish Connecting before acknowledgement and Confirmed only after a successful submission
- **AND** preparation by the delegated application SHALL leave Connecting

#### Scenario: Acknowledge a repeated success

- **WHEN** the same dialog repeats its initial 2xx after successful ACK submission
- **THEN** the session SHALL send the saved wire ACK and SHALL preserve the current state

### Requirement: Initial client terminal failures

A matching unsuccessful initial final with no retry or cancellation pending SHALL disconnect with its SIP status. Silence through the transaction timeout SHALL disconnect with local status 408 and without a received response. Failure ACK remains the responsibility of the INVITE transaction.

#### Scenario: Receive busy or time out

- **WHEN** the peer returns 486 to one initial INVITE and leaves a separate INVITE unanswered
- **THEN** only the first result SHALL retain a received response and the status causes SHALL be 486 and local 408 respectively

### Requirement: Initial invitation verification

Verification of an incoming initial INVITE SHALL leave sending and session acceptance to the application. An unsupported required option SHALL offer an owned 420 with Unsupported. Unsupported required media, encoding or language SHALL offer an owned 415 with the applicable Accept field.

#### Scenario: Verify without accepting

- **WHEN** a caller verifies a supported initial request or requests a rejection for an unsupported required option or entity
- **THEN** a supported request SHALL keep its state unchanged and an unsupported request SHALL provide the specific prepared response without emitting it

#### Scenario: Preserve all required options in a rejection

- **WHEN** unknown option tags appear across repeated Require fields beyond the width of one structured header row
- **THEN** the prepared 420 SHALL list each unknown option in the rendered Unsupported fields

### Requirement: Refusal of an unacceptable initial offer

Verification of a valid initial offer SHALL let the application decline its media semantics with an unsent 488. A refused offer SHALL remain uncommitted. A rejection SHOULD supply an explanatory Warning.

#### Scenario: Refuse available but unsupported media

- **WHEN** the acceptance policy rejects a valid PCMA-only offer in the supplied PCMU-only profile
- **THEN** verification SHALL provide a sendable 488 and SHALL create no session

### Requirement: Initial server session responses

A new server session SHALL start in Null. Preparing a provisional or final response SHALL leave the session state unchanged. Submitting 100 SHALL establish Incoming, tagged 180 SHALL establish Early and publish Incoming first when necessary, and a direct 2xx SHALL establish Connecting without intermediate progress. Submitting a local non-success final SHALL disconnect with that status without sending BYE.

#### Scenario: Submit the first response as ringing or success

- **WHEN** distinct server sessions submit only an initial 180 and only an initial 200 respectively
- **THEN** they SHALL send those responses and publish Incoming then Early, or Connecting directly, respectively

### Requirement: Initial server success acknowledgement and replay

The session SHALL own periodic repeats of the accepted initial 2xx on both reliable and unreliable transport. Start at T1, double up to T2 and stop on matching ACK or at 64 times T1 from the original response. Leave Timer L independent. A matching ACK before termination SHALL establish Confirmed without a response. An unrelated ACK or an ACK after timeout-driven termination begins SHALL NOT confirm the session.

#### Scenario: Repeat an unacknowledged TCP success

- **WHEN** a TCP INVITE 2xx remains unacknowledged
- **THEN** the success SHALL repeat on the original flow at the defined intervals and stop at the original deadline

#### Scenario: Confirm only the matching successful exchange

- **WHEN** the server receives an ACK with mismatched identity and then the successful dialog's matching ACK
- **THEN** only the matching ACK SHALL establish Confirmed and neither ACK SHALL receive a response from the session

#### Scenario: Acknowledge after transaction retirement

- **WHEN** the INVITE transaction retires independently and the successful dialog receives its matching ACK before the session's replay deadline
- **THEN** the session SHALL confirm and end its own retransmission schedule

### Requirement: Initial offered and offerless SDP placement

An offered initial INVITE SHALL place its offer in INVITE, its answer in the successful final and no SDP in ACK. An offerless initial INVITE SHALL carry no session offer, SHALL receive or send the offer in its successful final, and SHALL put the corresponding answer in ACK. Ordinary provisional responses SHALL NOT bind a new offer in the offerless path.

#### Scenario: Exchange offered and delayed full descriptions

- **WHEN** offered and offerless initial INVITEs complete
- **THEN** their offer and answer SHALL appear exactly at the defined signaling points

### Requirement: Initial preview and pending exchange isolation

An ordinary provisional answer to an offered initial INVITE SHALL act as an early preview. A matching successful final SHALL use the first answer from that branch and SHALL not complete an additional exchange. Pending media SHALL remain separate from committed descriptions. Non-success final content SHALL not become an active answer. Answers SHALL have media type, order, protocol and timing consistent with their offers.

#### Scenario: Preview and final repeat the same answer

- **WHEN** a client receives the same answer in 183 and the successful final of one branch
- **THEN** it SHALL report only one media exchange outcome and SHALL not add an answer to ACK

### Requirement: Initial remote offer notifications and refusal after success

A received offer SHALL be exposed before the associated answer is prepared. A configured richer offer notification SHALL replace the basic notification, and exchange outcomes SHALL be reportable separately from the SIP status. For a refused delayed initial offer carried by 2xx, the session SHALL acknowledge with a valid supplied answer then immediately initiate BYE.

#### Scenario: Delegate the remote offer to the configured callback

- **WHEN** the application registers both kinds of offer callback and the session receives a delayed offer
- **THEN** only the richer callback SHALL run, with sufficient context to supply an answer

### Requirement: Initial session lifetime

A retained session SHALL keep its terminal state and local or received cause readable until release. Associated dialog lookup SHALL atomically acquire an independently owned session reference while it remains registered. Release SHALL distinguish final destruction from release of a non-final reference.

#### Scenario: Inspect through final release

- **WHEN** a terminal notification and an explicit application hold reference the same session
- **THEN** the held session SHALL expose terminal state and cause and its final release SHALL report destruction
