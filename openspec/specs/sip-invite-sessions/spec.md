# sip-invite-sessions Specification

## Purpose
Define the SIP INVITE session entity and full SDP boundary used by the offer and answer state machines.

## Requirements

### Requirement: Session entity selection

An INVITE session entity inspector SHALL accept an unambiguous full application/sdp description in a plain body or multipart/mixed. An absent Content-Disposition SHALL select session for application/sdp. An explicitly unrelated disposition or a non-SDP part SHALL NOT supply the session description.

#### Scenario: Select a session part after unrelated content

- **GIVEN** a serialized mixed INVITE entity has an unrelated optional part before its only application/sdp session part
- **WHEN** the received entity is inspected
- **THEN** the complete second part SHALL supply the description

#### Scenario: Preserve selection with a SIP disposition extension

- **WHEN** an eligible SDP entity declares session disposition with a bare generic parameter
- **THEN** that parameter SHALL leave the entity eligible

### Requirement: Outgoing session entity construction

The session body helper SHALL encode the supplied full description as application/sdp. The mixed helper SHALL place that body first in an appendable multipart/mixed container.

#### Scenario: Append unrelated content after SDP

- **WHEN** an application builds a mixed session entity and appends an unrelated MIME part
- **THEN** the serialized SIP body SHALL expose the complete SDP first and the added part afterward

### Requirement: Session description inspection outcomes

Inspection SHALL distinguish absence, invalid or ambiguous session SDP, and a valid independently owned description. Absence SHALL allow the content of an otherwise valid offerless INVITE to be inspected successfully. Malformed or ambiguous descriptions SHALL report an error and yield no description.

#### Scenario: Distinguish absence from malformed or ambiguous SDP

- **WHEN** the inspector reads an entity with only unrelated optional content, an entity with malformed session SDP, and an entity with two eligible SDP parts
- **THEN** the first SHALL report absence and the others SHALL report a description error

#### Scenario: Distinguish an empty typed entity from a full description without media

- **WHEN** an entity explicitly identifies a zero-length application/sdp session body or carries a valid full description with zero media sections
- **THEN** the zero-length entity SHALL report invalid SDP
- **AND** the full description SHALL be returned as present

#### Scenario: Reject malformed full SDP fields

- **WHEN** a selected body or outbound description contains invalid mandatory timing, an invalid attribute field or a malformed media format
- **THEN** the operation SHALL report invalid SDP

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

### Requirement: Initial client end and cancellation admission

Ending a pending outgoing initial INVITE SHALL accept a local cause. When the transaction has received no provisional response, the session SHALL defer its CANCEL and return no prepared request. The first eligible provisional response SHALL drive the deferred CANCEL. Once provisional progress exists, a local end SHALL prepare a matching CANCEL for explicit submission.

#### Scenario: Defer end before provisional progress

- **WHEN** an application ends a sent initial INVITE before any provisional response and the peer then sends 100
- **THEN** the end SHALL initially return no request and the session SHALL submit the matching CANCEL after that provisional response

#### Scenario: Prepare explicitly after Trying

- **WHEN** the received 100 has moved the outgoing transaction to provisional progress and the application asks to end
- **THEN** a matching, owned CANCEL SHALL be prepared and the session SHALL keep its signaling state

### Requirement: Cancel a pending invitation and settle on the INVITE outcome

A matching CANCEL SHALL receive 200 and cause a pending server invitation to send 487 and disconnect. The client SHALL remain active after the CANCEL response and disconnect on its INVITE's termination. The client SHALL preserve its local cause independently of the INVITE status. Failure ACK SHALL NOT create another session transition.

#### Scenario: End a ringing invitation

- **WHEN** a matching CANCEL reaches the server while the initial invitation is ringing
- **THEN** CANCEL SHALL receive 200 and INVITE SHALL receive 487
- **AND** the client SHALL record the local cause and the INVITE status separately

### Requirement: Initial success racing local cancellation

A successfully answered INVITE SHALL survive cancellation and SHALL receive its successful ACK. The session SHALL suppress a deferred CANCEL when the first response is successful. A subsequent end request MAY prepare BYE after acknowledgement.

#### Scenario: First response succeeds despite requested end

- **WHEN** the first response is 200 on an invitation with a locally deferred CANCEL
- **THEN** the client SHALL confirm through its ACK without sending CANCEL
- **AND** a later explicit end SHALL prepare BYE on that confirmed dialog

### Requirement: Local established session end

An application SHALL be able to prepare and submit an end request on a confirmed session. Local participation SHALL end when the client transaction accepts BYE. The session SHALL publish Disconnected on final settlement or timeout and report the local cause apart from the BYE status.

#### Scenario: Local cause differs from the BYE outcome

- **WHEN** an application submits BYE with a supplied local cause and the peer returns 200
- **THEN** participation SHALL end before the final
- **AND** Disconnected SHALL preserve the local cause and the transaction's status separately

#### Scenario: Expire an unanswered BYE

- **WHEN** an accepted local BYE receives no answer
- **THEN** the session SHALL publish Disconnected on its transaction timeout

### Requirement: Gate a server's orderly BYE on successful acknowledgement

A callee SHALL withhold a submitted orderly BYE after initial success until the matching ACK or the original 64 × T1 deadline. It SHALL remain Connecting while waiting, and a matching ACK SHALL publish Confirmed before sending the queued BYE.

#### Scenario: Submit server end before ACK

- **WHEN** the server submits its prepared BYE while Connecting and the matching ACK then arrives
- **THEN** the server SHALL publish Confirmed before transmitting BYE and Disconnected only after that operation ends

### Requirement: Process peer BYE on an established session

A valid matching peer BYE SHALL end local participation, return 200 and publish the established session's terminal state. An ordinary peer end SHALL carry cause 200.

#### Scenario: Peer terminates an established call

- **WHEN** either established endpoint receives a valid matching BYE
- **THEN** it SHALL send 200 and publish Disconnected

### Requirement: Select the primary successful fork

A session SHALL report distinct unclaimed early branches on the originating session, with each received response available in order. The first successful unclaimed branch SHALL establish the primary dialog. Configuring a branch notification alone SHALL NOT create additional sessions.

#### Scenario: Second ringing branch answers first

- **WHEN** branches A and B ring and B sends the first unclaimed 2xx
- **THEN** the originating session SHALL report both tags and confirm only through B's ACK

### Requirement: Acknowledge successful branches independently

Every successful initial branch SHALL support independent ACK and repeated ACK. An application's claimed branch SHALL remain separate from the primary session and its progress. A successfully acknowledged unwanted branch SHALL be sent BYE without retargeting the primary dialog.

#### Scenario: An independently owned early branch answers first

- **WHEN** an application takes early branch ownership and the branch sends a success and repeat
- **THEN** both successes SHALL be delivered with that dialog for acknowledgement without advancing the primary

#### Scenario: Abandon a late successful branch

- **WHEN** a second successful branch arrives after the primary confirmed and the branch is unwanted
- **THEN** ACK SHALL use that branch's dialog before BYE
- **AND** the primary SHALL preserve its own identity and state

### Requirement: Retire unfinished initial branches

The client SHALL retire remaining early branches after a non-success final of the initial INVITE, or when the original 64 × T1 deadline from first success expires. Repeated successes SHALL NOT extend the deadline. Caller-held references SHALL survive retirement.

#### Scenario: Complete one branch and leave another early

- **WHEN** A succeeds, repeats its success, and B stays early through the original 64 × T1 deadline
- **THEN** B SHALL retire and A SHALL remain confirmed

#### Scenario: Initial INVITE fails without success

- **WHEN** the initial attempt receives 486 after early branch creation
- **THEN** all remaining early dialogs of that attempt SHALL retire

### Requirement: Opt-in initial INVITE redirect policy

A 302 SHALL finish its INVITE transaction using the unsuccessful final ACK contract. When the application configured a policy, the session SHALL offer eligible Contact targets on the originating session. Without a policy or eligible target, the session SHALL disconnect with the received status.

#### Scenario: Ignore a redirect without policy

- **WHEN** an initial INVITE receives 302 and a caller has no redirect policy
- **THEN** the transaction SHALL acknowledge the failure and the session SHALL disconnect with 302 without a fresh attempt

### Requirement: Stable and unique redirect targets

The session SHALL consider redirect targets serially by preference, preserving response order among equal values. A later redirect MAY insert a higher preference ahead of an untried lower preference. Each URI, including the original Request-URI, SHALL enter the traversal at most once.

#### Scenario: Merge a second preference list

- **WHEN** the original response offers B and C and accepted B redirects to the prior A and B plus a preferred D
- **THEN** D SHALL precede C without offering A or B again

### Requirement: New INVITE for a followed redirect

An accepted target SHALL use a fresh INVITE transaction and Via branch, the next CSeq, and the original Call-ID and local identity and tag. Ordinary follow SHALL preserve To identity and explicit replacement SHALL use the chosen target as To. The redirecting response's To tag SHALL NOT carry over.

#### Scenario: Follow with identity selection

- **WHEN** an application follows a Contact distinct from the original called identity
- **THEN** the request SHALL target the Contact and its untagged To SHALL reflect the chosen follow action

### Requirement: Redirect skip, stop and defer

Policy SHALL support skip, stop and defer. Skip advances to the next eligible target or exhausts the search with the last result. Stop SHALL end locally without sending another request. Deferral SHALL hold the current candidate until a definitive decision resumes it.

#### Scenario: Resume after deferral

- **WHEN** the application resumes with skip after a deferred candidate
- **THEN** the next notification MAY occur synchronously and MAY omit a received message

#### Scenario: Stop or exhaust

- **WHEN** the application stops or skips the final candidate
- **THEN** the session SHALL disconnect and SHALL NOT start another attempt
- **AND** the stop case SHALL report a local cause and the exhaustion case SHALL retain the last final status

### Requirement: Finish or continue a redirect attempt

An ordinary unsuccessful followed attempt SHALL permit the next candidate. Exhaustion SHALL expose the final failure. Global failure SHALL end the search. Success SHALL use normal dialog acknowledgement and leave remaining candidates untried.

#### Scenario: Exhaust ordinary failures

- **WHEN** two accepted targets answer 500 and 486 respectively
- **THEN** each attempt SHALL handle its own failure ACK and the terminal session cause SHALL be 486

#### Scenario: Terminate traversal after success or global failure

- **WHEN** a followed candidate answers 200 or 603 while more candidates remain
- **THEN** normal ACK handling or global failure SHALL settle the session without trying another target

### Requirement: Established re-INVITE and full SDP

Either role SHALL be able to prepare and submit an offered or offerless re-INVITE on its established dialog. Preparation SHALL send nothing and leave the session Confirmed. Successful acknowledgement SHALL keep the session Confirmed and expose the updated active descriptions. Supported full SDP SHALL interoperate with Pion SDP v3.0.20 in both initial and modification directions, including applicable provisional, final, ACK and mixed entities.

#### Scenario: Exchange and preserve full modified descriptions

- **WHEN** endpoints send offered and offerless requests with full SDP and the peer answers in the applicable response or ACK
- **THEN** the selected SDP SHALL preserve origin, timing, media, formats and direction, including a changed version and media port
- **AND** the same established dialog and session SHALL remain Confirmed

### Requirement: Application control of incoming re-INVITE

An offered incoming re-INVITE SHALL notify the application of its offer before response control. The application SHALL be able to send provisional and final responses or delegate an automatic success after an answer is available. An offerless incoming re-INVITE SHALL use the configured local-offer control or active local description without an incoming-offer notification.

#### Scenario: Application selects automatic or manual response

- **WHEN** an incoming modification delivers a remote offer and the application selects manual or automatic handling
- **THEN** the endpoint SHALL either accept application responses or send the success using its staged answer

#### Scenario: Solicit the active local offer

- **WHEN** an offerless incoming modification has no local-offer control and an active local description exists
- **THEN** the response SHALL offer that description for answering in ACK

### Requirement: Retain active parameters after an ordinary failure

An ordinary failed modification SHALL keep the previous active descriptions and Confirmed state. A completed Contact target refresh SHALL follow its dialog contract independently.

#### Scenario: Reject changed media

- **WHEN** a pending media change receives 488 and its failure is acknowledged
- **THEN** a later offerless re-INVITE SHALL still solicit the previous active description

### Requirement: Re-INVITE overlap and collision responses

The endpoint SHALL prevent a second local INVITE while an INVITE exchange is pending in either direction, including while an inbound final response awaits its ACK or deadline. A crossing incoming INVITE during an outgoing one SHALL receive 491. A higher-CSeq incoming INVITE before an earlier incoming final SHALL receive 500 with Retry-After from 0 to 10 seconds inclusive.

#### Scenario: Prevent overlapping media changes

- **WHEN** a second outgoing or incoming re-INVITE conflicts with a pending exchange
- **THEN** the second request SHALL be refused according to its direction and the first SHALL remain answerable

#### Scenario: An ACK for a pending offer or answer has not arrived

- **WHEN** an inbound modification crosses the initial success ACK or the ACK carrying a delayed answer
- **THEN** the endpoint SHALL respond with 491 while the dialog remains live
- **AND** an exact success ACK SHALL lift the local overlap gate without shortening Timer L

### Requirement: Single retry after collision

When the application elects a retry after 491, the session SHALL schedule at most one attempt. The delay SHALL be randomly selected in 10 ms units between 2.1 and 4 seconds for a Call-ID creator or 0 and 2 seconds otherwise.

#### Scenario: Retry a still-wanted modification

- **WHEN** an outgoing re-INVITE receives 491 and retry was selected
- **THEN** one replacement request SHALL be sent inside the delay range if the session can still modify

### Requirement: Cancel modification without ending the session

An application SHALL be able to cancel a pending outgoing re-INVITE separately from ending the session. Before provisional progress it SHALL defer CANCEL with no prepared request. On provisional progress it SHALL send the deferred CANCEL or allow explicit preparation and submission after progress.

#### Scenario: Cancel an outgoing re-INVITE

- **WHEN** the application requests cancellation before or after a provisional response
- **THEN** the session SHALL defer or prepare the matching CANCEL according to the current INVITE progress

### Requirement: Inbound modification cancellation

A matching CANCEL SHALL receive 200. If the proposed change has not taken effect, a pending re-INVITE SHALL receive 487 and the old session parameters SHALL survive. If a change has already executed, the server SHOULD complete a still-pending exchange with success. An already sent success SHALL survive cancellation and SHALL be acknowledged.

#### Scenario: Cancel before or after execution

- **WHEN** the server receives a matching CANCEL before application execution or after the executed claim
- **THEN** the request SHALL receive 200 and the modification SHALL settle with 487 or success respectively
- **AND** the established session SHALL not be ended by cancellation

### Requirement: Modification success acknowledgement timeout

A 2xx to re-INVITE SHALL repeat on the original schedule until matching ACK or original 64 × T1. At unacknowledged expiry the server SHOULD end the original dialog by BYE, subject to a newer re-INVITE after target refresh as specified by RFC 6141.

#### Scenario: No ACK for a modification final

- **WHEN** the original 64 × T1 elapses after modification success without the matching ACK
- **THEN** replay SHALL stop and the server SHOULD send BYE to terminate that dialog

### Requirement: End on outgoing modification dialog loss

A received 481 or 408, or local outgoing re-INVITE timeout, SHALL trigger BYE and Disconnected with the corresponding cause. Transaction ACK to a received unsuccessful final SHALL precede BYE. Silence SHALL use a local 408.

#### Scenario: Explicit failure or silence

- **WHEN** an outgoing modification receives a dialog-loss status or times out
- **THEN** BYE SHALL follow the applicable failure acknowledgement and the session SHALL retain the original cause

#### Scenario: An admitted modification crosses session termination

- **WHEN** BYE ends participation while an admitted re-INVITE still awaits its final
- **THEN** the receiver SHALL complete any pending inbound transaction with its applicable final
- **AND** the UAC SHALL acknowledge a valid late 2xx without committing media again
- **AND** an ended outgoing modification waiting in Proceeding SHALL release its holds at a bounded deadline

### Requirement: Confirm INVITE after negotiated reliable media

A reliably completed provisional offer and answer SHALL allow SDP-free INVITE success and ACK on the same dialog. The session SHALL keep the INVITE success acknowledgment lifecycle and preserve any newer accepted descriptions. Ordinary progress without a complete reliable exchange SHALL retain its original SDP placement.

#### Scenario: Confirm without repeating an early answer

- **WHEN** a negotiated provisional offer and answer completes and the server sends INVITE success
- **THEN** the client SHALL acknowledge that success independently of the PRACK transaction
- **AND** redundant SDP SHALL leave the already active pair intact
