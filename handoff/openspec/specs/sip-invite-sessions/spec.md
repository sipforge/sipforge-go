# sip-invite-sessions Specification

## Purpose

Define application-visible SIP INVITE session signaling, dialog and transaction coordination, and carriage of full SDP descriptions interoperable with Pion SDP.

## Requirements

### Requirement: Initial client session initiation

A client INVITE session SHALL associate with an existing client dialog and start in Null. Preparing the initial INVITE SHALL leave it in Null. Successful submission SHALL enter Calling and report local initiation.

#### Scenario: Prepare and submit an initial INVITE
- **GIVEN** a newly created client session
- **WHEN** the caller prepares and then successfully submits its initial INVITE
- **THEN** the session SHALL remain Null after preparation and publish Calling at submission
- **AND** the submission outcome SHALL report local initiation.

### Requirement: Client early progress

The client session SHALL distinguish INVITE transaction progress from session state notifications. An untagged 100 SHALL leave the session Calling. A matching tagged provisional response establishing an ordinary early branch SHALL publish Early.

#### Scenario: Trying followed by ringing
- **GIVEN** a client session in Calling with transaction notifications enabled
- **WHEN** an untagged 100 and then a matching tagged 180 arrive
- **THEN** the 100 SHALL be observable as transaction progress without a session state change
- **AND** the 180 SHALL publish Early.

### Requirement: Client success confirmation

A matching initial 2xx SHALL enter Connecting from Calling or Early. The session SHALL submit the dialog ACK by default, or ask the application to submit it when ACK handling is delegated. Successful ACK submission SHALL enter Confirmed. Preparing a delegated ACK SHALL leave the session Connecting.

#### Scenario: Delegate the ACK for a direct success
- **GIVEN** a client session in Calling with delegated ACK handling
- **WHEN** an initial 200 arrives and the application prepares and later submits the requested ACK
- **THEN** the session SHALL publish Connecting before requesting ACK handling
- **AND** the session SHALL remain Connecting until successful ACK submission and then publish Confirmed
- **AND** no Early notification SHALL be issued.

#### Scenario: Automatically acknowledge success after ringing
- **GIVEN** a client session in Early using default ACK handling
- **WHEN** the matching initial 200 arrives
- **THEN** the session SHALL publish Connecting, submit the successful dialog ACK, and publish Confirmed on successful submission.

### Requirement: Replay of a successful dialog ACK

The client SHALL acknowledge each delivered repeat of a matching INVITE 2xx using its successful dialog and the acknowledged INVITE CSeq under the dialog ACK contract. Once the ACK has been submitted, repeats SHALL reuse it, including any owed answer, without requesting delegation again or repeating session confirmation. A repeat before a delegated ACK is submitted MAY request handling again.

#### Scenario: Success repeats after delegated ACK
- **GIVEN** a client whose delegated ACK carrying an SDP answer has been submitted
- **WHEN** the same dialog repeats the 200 with the same INVITE CSeq
- **THEN** another ACK carrying that answer SHALL go to that dialog
- **AND** the session SHALL neither request ACK handling again nor repeat Connecting or Confirmed.

#### Scenario: Success repeats before delegated ACK
- **GIVEN** a client still in Connecting with a prepared but unsubmitted delegated ACK
- **WHEN** a matching repeat arrives
- **THEN** the session SHALL remain Connecting while the ACK is pending
- **AND** the application MAY receive another ACK handling notification.

### Requirement: Initial client failure outcome

An ordinary unsuccessful initial final with no retry or cancellation pending SHALL disconnect the session with the received status as cause. An unanswered initial INVITE transaction timeout SHALL disconnect it with local cause 408. Non-success ACK behavior SHALL follow the INVITE transaction contract.

#### Scenario: Receive busy
- **GIVEN** a sent initial INVITE with no retry or cancellation pending
- **WHEN** the peer returns 486
- **THEN** the session SHALL publish Disconnected with cause 486
- **AND** the INVITE transaction SHALL handle the failure ACK.

#### Scenario: No response
- **GIVEN** an unanswered initial INVITE
- **WHEN** its transaction expires
- **THEN** the session SHALL publish Disconnected with local cause 408 and without a received SIP response.

### Requirement: Initial request verification

The application SHALL be able to verify an incoming initial INVITE against local acceptance capabilities and request an unsent rejection on failure. Verification SHALL neither accept an invitation nor transmit a response. An unsupported required SIP option SHALL yield 420 with Unsupported listing the unsupported option (RFC 3261 §§8.2.2.3, 20.32 and 21.4.15).

#### Scenario: Verify an ordinary supported request
- **GIVEN** a supported incoming initial INVITE
- **WHEN** the application verifies it
- **THEN** verification SHALL succeed and leave response selection to the application.

#### Scenario: Verify an unknown required option
- **GIVEN** an incoming initial INVITE requiring an unsupported option
- **WHEN** verification requests a rejection response
- **THEN** verification SHALL fail and provide a 420 with that option in Unsupported
- **AND** the application SHALL be able to submit the response without creating a session or receiving a session state event.

### Requirement: Server session and response preparation

A newly associated server INVITE session SHALL be in Null. The application SHALL be able to prepare the first provisional or final response from the incoming INVITE and later responses from the session, supplying status and optional reason and local description where applicable. Preparation SHALL leave the current state unchanged and return the response for explicit submission.

#### Scenario: Prepare before any state notification
- **GIVEN** a server session just associated with an incoming initial INVITE and its server dialog without a state notification
- **WHEN** the application prepares a first response
- **THEN** the response SHALL be available for explicit submission and the session SHALL stay Null.

### Requirement: Initial server progress and acceptance

Submitting initial server responses SHALL publish session progress by status. A first 100 SHALL enter Incoming. A tagged 180 SHALL enter Early, publishing Incoming first if the session was Null. A 200 SHALL enter Connecting directly from the current state. Notifications MAY be synchronous with submission.

#### Scenario: Submit the first response as 180
- **GIVEN** a server session in Null
- **WHEN** its application submits a tagged 180 as its first response
- **THEN** the session SHALL publish Incoming and Early in that order
- **AND** only the requested 180 SHALL be sent.

#### Scenario: Send Trying, ringing and success
- **GIVEN** a server session in Null
- **WHEN** the application submits 100, a tagged 180 and then 200
- **THEN** it SHALL publish Incoming, Early and Connecting in order.

#### Scenario: Submit direct success
- **GIVEN** a server session in Null
- **WHEN** the application submits its first response as 200
- **THEN** the session SHALL publish Connecting without Incoming or Early and without sending an intermediate provisional response.

### Requirement: Server success confirmation

A server session still awaiting ACK for its initial success SHALL enter Confirmed when the matching ACK arrives before timeout-driven termination begins. A mismatched ACK SHALL leave it awaiting the matching ACK. The successful ACK SHALL receive no SIP reply.

#### Scenario: Ignore a mismatched success ACK
- **GIVEN** a server session in Connecting
- **WHEN** an ACK refers to another dialog or a different INVITE CSeq
- **THEN** this session SHALL remain Connecting and keep its success retransmission schedule.

#### Scenario: Receive the initial success ACK
- **GIVEN** a server session in Connecting
- **WHEN** the matching dialog ACK arrives for the successful INVITE CSeq
- **THEN** the server session SHALL publish Confirmed without sending an ACK response.

#### Scenario: ACK after timeout-driven termination starts
- **GIVEN** an initial success timed out and the server sent BYE to terminate the dialog
- **WHEN** the delayed ACK for the initial success arrives before BYE completes
- **THEN** the server session SHALL continue termination without publishing Confirmed.

### Requirement: Server success retransmission

The server SHALL repeat an unacknowledged INVITE 2xx independently of transaction retention, on reliable and unreliable transports. The first repeat SHALL occur after T1, and repeat intervals SHALL double up to T2. Repetition SHALL cease on matching ACK or at 64 × T1 from the original response (RFC 3261 §13.3.1.4).

#### Scenario: Repeat until the matching ACK
- **GIVEN** an INVITE success sent with T1 of 25 ms and T2 of 100 ms
- **WHEN** no matching ACK arrives for the first four retransmission opportunities
- **THEN** the scheduled repeats SHALL be at 25, 75, 175 and 275 ms after the original response
- **AND** a later matching ACK SHALL stop the repeats without shortening Timer L.

#### Scenario: No ACK over a reliable transport
- **GIVEN** a 2xx sent over a reliable transport
- **WHEN** the peer sends no matching ACK
- **THEN** the server SHALL repeat the 2xx on the same interval schedule up to the 64 × T1 deadline.

### Requirement: Server termination after missing success ACK

At 64 × T1 after an INVITE or re-INVITE success without matching ACK, the server SHOULD terminate the dialog by BYE (RFC 3261 §§13.3.1.4, 14.2). For an initial success using this termination path, it SHALL include SIP cause 408 in the BYE Reason (RFC 3326 §2), remain Connecting until the BYE outcome, and report Disconnected with local cause 408.

#### Scenario: Termination after missing ACK
- **GIVEN** an initial 200 with no matching ACK by the deadline
- **WHEN** the server sends BYE to terminate and receives its final response or the BYE transaction expires
- **THEN** the session SHALL publish Disconnected with local cause 408.

#### Scenario: Modification success remains unacknowledged
- **GIVEN** a server sent 200 for a re-INVITE on an established dialog
- **WHEN** 64 × T1 elapses from that success without its matching ACK
- **THEN** successful-response retransmission SHALL stop
- **AND** the server SHOULD send BYE to terminate that dialog.

### Requirement: Local refusal of an initial invitation

The server SHALL support refusing a pending initial INVITE by preparing a non-success final, including through the local end operation. Submitting that response SHALL disconnect the session with the chosen failure status and SHALL NOT send BYE.

#### Scenario: Refuse before or after ringing
- **GIVEN** an incoming initial invitation in Null or Early with no final response
- **WHEN** the application submits the prepared 486 refusal
- **THEN** the session SHALL publish Disconnected with cause 486
- **AND** the refusal SHALL be sent on the INVITE transaction without BYE.

### Requirement: Outgoing initial cancellation gating

When a caller requests local termination of a sent pending initial INVITE, the session SHALL accept a local cause. If no provisional response has arrived, it SHALL defer cancellation and return without a request to submit. If a provisional later arrives while the INVITE remains pending, it SHALL send the deferred CANCEL. Once provisional progress exists, the end operation SHALL prepare a matching CANCEL for explicit submission (RFC 3261 §9.1).

#### Scenario: Defer CANCEL until Trying
- **GIVEN** a pending initial INVITE with no response
- **WHEN** the application requests termination and the session later receives an untagged 100 while the INVITE remains pending
- **THEN** the end operation SHALL initially return success without an outgoing CANCEL
- **AND** receipt of the 100 SHALL cause the matching CANCEL to be sent.

#### Scenario: Prepare CANCEL after Trying
- **GIVEN** an initial INVITE still in Calling after an untagged 100
- **WHEN** the application requests termination
- **THEN** the operation SHALL prepare CANCEL under the transaction matching rules without disconnecting the session.

### Requirement: Initial cancellation outcome

A matching CANCEL SHALL receive 200 and SHALL produce 487 on a still-pending initial INVITE, disconnecting the server session with cause 487. A CANCEL reply alone SHALL NOT disconnect the client. A 487 for the canceled INVITE SHALL disconnect it and preserve the selected local cause separately from the transaction status (RFC 3261 §9.2).

#### Scenario: Cancel a ringing invitation
- **GIVEN** an initial INVITE with established ringing progress
- **WHEN** the matching CANCEL arrives before the server sends a final
- **THEN** the server SHALL send 200 for CANCEL and 487 for INVITE and disconnect with cause 487
- **AND** the client SHALL disconnect on the INVITE failure, preserving its local cause
- **AND** processing the failure ACK SHALL produce no new server session state.

### Requirement: Success racing cancellation

A final INVITE response already sent SHALL survive cancellation. A client receiving a racing success SHALL acknowledge its successful dialog without sending a deferred CANCEL for the completed INVITE. If the application still wants to terminate, it SHALL be able to submit BYE after ACK under RFC 3261 §§9.2 and 13.2.2.4.

#### Scenario: First response succeeds after end was requested
- **GIVEN** a caller that requested termination before any provisional response
- **WHEN** the first response is 200
- **THEN** the client SHALL send the successful ACK and confirm the session without sending late CANCEL
- **AND** a subsequent explicit end request SHALL prepare BYE.

### Requirement: Local established session end

Local end of a Confirmed session SHALL prepare BYE for explicit submission under the dialog request contract. Local participation SHALL end when BYE is passed to its client transaction. The session SHALL publish Disconnected on the BYE final or timeout and report a supplied local cause separately from the BYE transaction outcome (RFC 3261 §15.1.1).

#### Scenario: BYE final and local cause differ
- **GIVEN** a Confirmed session and an application-supplied local end cause
- **WHEN** its prepared BYE is submitted and the peer returns 200
- **THEN** local participation SHALL end upon transaction submission
- **AND** Disconnected SHALL follow the BYE final with the supplied local cause.

#### Scenario: No answer to BYE
- **GIVEN** a Confirmed session with a submitted local BYE
- **WHEN** the BYE transaction times out
- **THEN** the session SHALL publish Disconnected.

### Requirement: Server BYE confirmation gating

The callee SHALL withhold BYE before successful acceptance and, after acceptance, SHALL defer sending a submitted orderly local BYE until the matching ACK or the 64 × T1 deadline (RFC 3261 §15).

#### Scenario: Local end while awaiting ACK
- **GIVEN** a server session in Connecting that has received a local end request
- **WHEN** the prepared BYE is submitted before ACK and the matching ACK then arrives
- **THEN** BYE SHALL stay off the wire until ACK arrives
- **AND** the session SHALL publish Confirmed before sending BYE and publish Disconnected on its outcome.

### Requirement: Peer established session end

A valid matching peer BYE on an established session SHALL end local participation, return 200 and publish Disconnected. In the ordinary peer termination case the session SHALL expose cause 200 (RFC 3261 §15.1.2).

#### Scenario: Peer ends an established session
- **GIVEN** an established session at either endpoint
- **WHEN** a valid matching peer BYE arrives
- **THEN** the endpoint SHALL respond 200 to BYE and publish Disconnected with cause 200.

### Requirement: Session reference lifetime

The application SHALL be able to retain a session across signaling callbacks and read its terminal state and cause until it releases its reference. Dialog session lookup SHALL return the retained associated session. A release that destroys the session SHALL distinguish that result from release of a non-final reference.

#### Scenario: Retain through the terminal notification
- **GIVEN** an application-owned session reference in the dialog lifetime and synchronization contract
- **WHEN** the session disconnects and the application later releases its final reference after signaling has completed
- **THEN** its terminal state and cause SHALL remain readable while held
- **AND** the final release SHALL report destruction.

### Requirement: Primary session selection across forks

Without an application fork handoff, tagged ringing from distinct branches SHALL be reported on the same originating session with each response available to the observer. The first matching success SHALL select the primary branch and enter Connecting for that branch. Configuring the new-session callback alone SHALL NOT require automatic creation of additional INVITE session objects.

#### Scenario: A second early branch answers first
- **GIVEN** an originating session with no dialog fork handoff and early replies from A and B
- **WHEN** B sends the first successful final
- **THEN** the primary session SHALL expose each ringing response with its tag in reception order
- **AND** the primary session SHALL confirm through ACK of B even though A rang first.

### Requirement: Independent fork acknowledgment

Every successful initial INVITE branch SHALL receive its own matching ACK, with repeats acknowledged within that branch. An application can take branch ownership through the dialog fork handler. A success belonging to another owned branch SHALL NOT advance the primary session or trigger its ACK. An unwanted confirmed branch SHALL receive BYE after ACK (RFC 3261 §13.2.2.4).

#### Scenario: An independently owned early branch answers first
- **GIVEN** an early fork handed off through the dialog fork handler while the primary branch is awaiting its final
- **WHEN** the fork sends 200 and then repeats it before the primary receives a success
- **THEN** each success SHALL be delivered for acknowledgment of that fork, using its own dialog
- **AND** no ACK or Connecting or Confirmed event SHALL result for the primary branch.

#### Scenario: Decline a late successful branch
- **GIVEN** a confirmed primary and a later successful fork that the client elects to abandon
- **WHEN** the client receives that fork's success
- **THEN** it SHALL ACK that fork and then send BYE on it without retargeting the primary.

### Requirement: Remaining early dialog termination

The client SHALL terminate the early dialogs of a failed initial INVITE upon its non-success final. After the first success, it SHALL terminate branches still early at 64 × T1 from that success. Repeated successes SHALL leave this deadline unchanged. Confirmed branches and caller-held references SHALL follow their own dialog contracts (RFC 3261 §§13.2.2.3–13.2.2.4).

#### Scenario: Leave an early branch after confirming another
- **GIVEN** early dialogs A and B started by the same initial INVITE
- **WHEN** A succeeds, repeats its success, and 64 × T1 elapses from its first success while B is still early
- **THEN** B SHALL end at the original deadline, A SHALL stay confirmed and any caller-held references SHALL remain valid through their release.

#### Scenario: Final failure of the initial attempt
- **GIVEN** early dialogs started by a pending initial INVITE and no successful final
- **WHEN** the initiating client receives the final 486
- **THEN** all early dialogs created by that attempt SHALL end under the dialog lifetime rules.

### Requirement: Redirect policy entry

A 302 SHALL complete the current INVITE attempt under the non-success transaction ACK contract. Without redirect handling or with no eligible Contact candidate, the session SHALL disconnect with the received status. With policy configured, it SHALL offer each eligible candidate to the application on the original session before attempting that candidate.

#### Scenario: Redirect without policy
- **GIVEN** an outgoing initial INVITE with no redirect handler
- **WHEN** a 302 arrives with a Contact candidate
- **THEN** the INVITE transaction SHALL handle the failure ACK
- **AND** the session SHALL disconnect with cause 302 without a fresh INVITE.

### Requirement: Redirect candidate ordering and uniqueness

Redirect candidate processing SHALL be serial. Higher explicit q SHALL precede lower explicit q, and equal explicit weights in one response SHALL preserve response order. A later redirect MAY add a candidate ahead of untried lower-preference candidates. The target set SHALL admit each URI at most once, including the original Request-URI (RFC 3261 §8.1.3.4).

#### Scenario: A second redirect repeats prior targets and adds a preferred target
- **GIVEN** an initial URI A and a 302 listing B and C in descending q order
- **WHEN** the application accepts B and B redirects to A, B and newly preferred D
- **THEN** D SHALL be offered before the still-untried lower-q C
- **AND** neither A nor B SHALL be offered again.

### Requirement: Following a redirect candidate

Accepting a redirect candidate SHALL initiate a fresh INVITE transaction to that Contact, with a new top Via branch, the same Call-ID and local identity and tag, and the next numeric CSeq. Ordinary acceptance SHALL retain the called identity in To. Explicit acceptance with replacement SHALL use the chosen candidate as the called identity. Neither SHALL carry the redirecting To tag.

#### Scenario: Accept with or without identity replacement
- **GIVEN** a redirect offering a Contact distinct from the original called identity
- **WHEN** the application accepts the candidate
- **THEN** the new INVITE SHALL use the chosen target and a fresh transaction without the redirecting To tag
- **AND** its To identity SHALL remain the original unless the replacement action was selected.

### Requirement: Redirect skip, stop and deferral

The redirect decision SHALL support skipping the candidate, stopping with a local disconnected outcome, or deferring without an attempt or next candidate notification. A deferred decision SHALL accept a later definitive action. Resumption MAY notify another candidate or disconnection synchronously, including without a received SIP message.

#### Scenario: Resume a deferred decision
- **GIVEN** a candidate held by a deferred decision without a fresh INVITE
- **WHEN** the application resumes with skip and no received message
- **THEN** the next eligible candidate SHALL be offered if available
- **AND** its notification MAY occur before resumption returns and may lack a received SIP message.

#### Scenario: Stop instead of following a candidate
- **GIVEN** a redirect decision with untried candidates
- **WHEN** the application selects stop
- **THEN** the session SHALL report a local disconnected outcome without attempting any remaining candidate.

#### Scenario: Skip the final candidate
- **GIVEN** a single 302 whose earlier candidates were skipped
- **WHEN** the application skips the last candidate
- **THEN** the session SHALL disconnect with cause 302 without a fresh INVITE.

### Requirement: Redirect attempt completion

The session SHALL consider remaining redirect candidates after ordinary non-global failure of a followed candidate. Exhaustion SHALL expose the final failure. A global failure SHALL stop the attempt. A success SHALL follow normal successful ACK handling and leave remaining candidates untried.

#### Scenario: Exhaust candidates with ordinary failures
- **GIVEN** an original 302 and two accepted candidates
- **WHEN** the first candidate returns 500 and the second returns 486
- **THEN** both failures SHALL be handled by their respective INVITE transactions
- **AND** the session SHALL disconnect with cause 486 after exhausting candidates.

#### Scenario: Success or global failure ends the search
- **GIVEN** remaining untried candidates
- **WHEN** a followed candidate returns 200 or 603
- **THEN** the session SHALL process the 200 by normal success handling or disconnect on 603
- **AND** it SHALL NOT initiate another candidate.

### Requirement: Offered INVITE placement

An offered initial INVITE or re-INVITE SHALL carry the full supplied local offer. Its successful final SHALL carry the full answer for the matching dialog and exchange. ACK SHALL carry no SDP for this exchange (RFC 3261 §§13.2.1, 13.2.2.4 and 14).

#### Scenario: Exchange full documents for an offered INVITE
- **GIVEN** a full local offer and an answer supplied by the accepting endpoint
- **WHEN** an offered initial INVITE or re-INVITE completes successfully in either direction
- **THEN** the complete offer SHALL be conveyed in INVITE and the complete answer in 200
- **AND** ACK SHALL carry no SDP.

### Requirement: Offerless INVITE placement

An initial INVITE or re-INVITE prepared without a local offer SHALL contain no session offer. The successful final SHALL carry the full offer, and the successful ACK SHALL carry the full answer for that dialog and exchange. An ordinary provisional response SHALL NOT bind a new offer in this pattern (RFC 3261 §§13.2.1, 13.3.1.4 and 14).

#### Scenario: Supply the late answer before ACK
- **GIVEN** an offerless initial INVITE or re-INVITE
- **WHEN** its successful final carries a full offer in either direction
- **THEN** that offer SHALL be available for the answering application
- **AND** the full supplied answer SHALL be carried in the ACK for the matching INVITE.

### Requirement: Ordinary provisional answer preview

For an offered INVITE with an ordinary provisional answer preview, the successful final SHALL repeat the same answer for that branch. The client SHALL use the first matching description as the answer and SHALL NOT complete a second offer/answer exchange for the repeated answer (RFC 3261 §13.2.1).

#### Scenario: Answer preview at 183 and repeated at 200
- **GIVEN** an offered INVITE
- **WHEN** the same full answer arrives in a 183 and the matching 200
- **THEN** the application SHALL observe one successful offer/answer result
- **AND** the successful ACK SHALL carry no further answer.

### Requirement: Pending offer isolation

The session SHALL correlate offers and answers to the dialog and INVITE exchange. It SHALL NOT initiate a new offer on a dialog while its local or remote offer is unresolved. A non-success final body SHALL NOT complete offer/answer (RFC 3264 §4 and RFC 6337 §3.1).

#### Scenario: Capability description in an unsuccessful answer
- **GIVEN** an INVITE with a pending offer
- **WHEN** 488 carries a full SDP capability description
- **THEN** that description SHALL NOT become the negotiated answer or replace the active remote description.

### Requirement: Remote offer and exchange notifications

The session SHALL expose a received offer so the application can supply a local answer before the corresponding response or ACK. When the richer offer notification is configured it SHALL replace the basic notification. A configured offer/answer completion notification SHALL expose the exchange outcome independently of the SIP final status.

#### Scenario: Supply an answer through the configured offer notification
- **GIVEN** both basic and richer remote offer notifications are configured
- **WHEN** an INVITE exchange receives a full remote offer
- **THEN** the richer notification SHALL expose it for answering without also invoking the basic notification
- **AND** exchange completion SHALL be reportable separately from the SIP result.

### Requirement: Unacceptable offer in a successful response

For an unacceptable offer in an initial 2xx, the client SHALL send a valid answer in the ACK and immediately send BYE. It SHOULD follow the same procedure for a re-INVITE success (RFC 3261 §§13.2.2.4 and 14.2).

#### Scenario: Decline a delayed initial offer after receiving success
- **GIVEN** an offerless initial INVITE and a valid but unacceptable offer in 200
- **WHEN** the client rejects the session on the basis of the offer
- **THEN** it SHALL send an ACK containing a valid answer and then immediately send BYE on that dialog.

### Requirement: Session body selection

An initial INVITE or re-INVITE exchange SHALL recognize an unambiguous application/sdp session entity in a plain body or in multipart/mixed. Application/sdp SHALL default to session disposition in the absence of an explicit disposition. An unrelated optional part SHALL NOT supply an offer or answer (RFC 5621 §§4.2, 8.2–8.4).

#### Scenario: Select a mixed session part after an optional part
- **GIVEN** a mixed INVITE with one optional unrelated part preceding its only full application/sdp session part
- **WHEN** the session inspects the body
- **THEN** the second part SHALL supply the complete offer.

### Requirement: Outgoing mixed session body construction

The outgoing mixed session-body helper SHALL create a multipart body with the supplied full SDP first. The application SHALL be able to append additional parts using the multipart contract.

#### Scenario: Construct an outgoing mixed offer
- **GIVEN** a supplied full SDP offer and an unrelated part
- **WHEN** the application creates the mixed body with that helper and appends the unrelated part
- **THEN** extraction under the multipart contract SHALL expose the full SDP in the first part and the unrelated part afterward.

### Requirement: Session description inspection outcomes

Inspection of incoming or outgoing content SHALL distinguish absence of session SDP, invalid session SDP with an error, and a successfully read description. Absence of session SDP SHALL permit an otherwise valid offerless INVITE. Invalid session SDP SHALL NOT be delivered as a valid description.

#### Scenario: Inspect absent and invalid descriptions
- **GIVEN** one INVITE with only an unrelated optional entity and another with malformed application/sdp session content
- **WHEN** the application inspects the INVITEs
- **THEN** it SHALL get absence for the first and an invalid-description error for the second.

### Requirement: Unsupported required request content

Verification SHALL reject unsupported required request media types with 415 and Accept listing supported types. For unsupported required encoding or language it SHALL supply Accept-Encoding or Accept-Language respectively (RFC 3261 §8.2.3).

#### Scenario: Required content type is unsupported
- **GIVEN** an INVITE with required session content of an unsupported media type
- **WHEN** the application requests the verification rejection
- **THEN** verification SHALL provide an unsent 415 with Accept including application/sdp for the supported SDP profile
- **AND** the application SHALL be able to send it without creating a session.

### Requirement: Refusal of a valid unacceptable offer

Verification SHALL offer 488 for a valid PCMA-only offer in the supplied PCMU-only acceptance profile. For recognized but unacceptable offers, a 488 SHOULD include an explanatory Warning (RFC 3261 §13.3.1.3). A refused offer SHALL NOT become active.

#### Scenario: Decline a valid Pion PCMA-only offer
- **GIVEN** an incoming initial INVITE with a valid full PCMA-only offer produced by Pion SDP v3.0.20 and a supplied media service limited to PCMU
- **WHEN** the application verifies the invitation and requests the rejection
- **THEN** verification SHALL provide a transmittable 488 without creating a session
- **AND** the description SHALL NOT become active through that failed exchange.

### Requirement: Full SDP interoperability with Pion

For supported full SDP profiles, incoming documents produced by github.com/pion/sdp/v3 v3.0.20 SHALL reach the consumer with their signaling semantics preserved. Actual outbound session entities SHALL decode using that version and preserve the supplied description's corresponding semantics under RFC 8866 §5 and RFC 3264 §§5–6 and 8.

#### Scenario: Exercise full SDP in both signaling directions
- **GIVEN** full documents with origin identity and version, session name, timing, connection scope, ordered media, ports, protocols, payloads and attributes, including RTP/AVP audio and payload 0 with PCMU mapping and sendrecv semantics
- **WHEN** the endpoints exchange offered and offerless initial INVITEs and re-INVITEs in both directions, including SDP in 183, 200, ACK and a selected mixed part where applicable
- **THEN** the consumer SHALL receive and interpret each applicable Pion-produced document in its signaling role
- **AND** independently parsing each extracted outbound full document with Pion v3.0.20 SHALL recover its corresponding semantics, including default direction where used.

#### Scenario: Preserve the changed description
- **GIVEN** an established session and a full updated offer from the same origin with an incremented origin version and changed media port
- **WHEN** the matching re-INVITE offer/answer exchange succeeds
- **THEN** the active remote description SHALL expose the new version and port.

### Requirement: Established session modification

Either endpoint SHALL be able to prepare and submit an offered or offerless re-INVITE on its established session's dialog. Preparation SHALL neither transmit nor change the session state. Ordinary success through ACK SHALL leave the same session Confirmed without repeating the initial state sequence. The request MAY supply a new Contact under the dialog target-refresh contract.

#### Scenario: Send an update on the original dialog
- **GIVEN** a Confirmed session with an established offer/answer result
- **WHEN** an endpoint prepares and submits a re-INVITE and the success is acknowledged
- **THEN** the request SHALL stay on that dialog and the session SHALL stay Confirmed
- **AND** preparation by itself SHALL produce neither traffic nor a session state event.

### Requirement: Application control of an offered incoming modification

For an offered inbound re-INVITE, the session SHALL expose the offer before any configured response-control callback. The application SHALL be able to take responsibility for provisional and final responses or delegate an automatic success after supplying an acceptable answer. Delegation SHALL NOT itself produce a failure response.

#### Scenario: Delegate the success response
- **GIVEN** a Confirmed session with response control configured
- **WHEN** a re-INVITE carries an offer and the application supplies an answer then delegates response handling
- **THEN** the offer notification SHALL precede the response-control callback
- **AND** the endpoint SHALL send success with that answer.

#### Scenario: Application responds to a modification
- **GIVEN** a Confirmed session receiving an offered re-INVITE
- **WHEN** the application selects manual handling and submits a provisional response followed by its selected final
- **THEN** the endpoint SHALL send those responses on the re-INVITE transaction.

### Requirement: Local offer for an incoming offerless modification

For a valid offerless re-INVITE, the endpoint SHALL be able to supply a fresh description through its configured local-offer control or offer the active local description by default. It SHALL NOT publish an incoming-offer notification for the bodyless request.

#### Scenario: Solicit the active description
- **GIVEN** a Confirmed session with an active local description and no fresh-offer control
- **WHEN** the peer sends an offerless re-INVITE
- **THEN** the successful response SHALL carry the full active local offer for answering in ACK without an incoming-offer notification.

### Requirement: Established parameters after ordinary failed modification

An ordinary failed re-INVITE before changes take effect SHALL leave the established session Confirmed with its previous parameters. Any completed target refresh SHALL follow the dialog contract independently (RFC 3261 §14.1 and RFC 6141 §§4.6–4.7).

#### Scenario: Reject proposed media changes
- **GIVEN** a Confirmed session and a proposed description change that has not taken effect
- **WHEN** the re-INVITE receives 488 and its failure is acknowledged
- **THEN** the session SHALL stay Confirmed and retain the prior description
- **AND** a later offerless re-INVITE SHALL still be able to solicit it.

### Requirement: Outbound INVITE overlap

The endpoint SHALL prevent a further local INVITE from starting while an INVITE exchange is pending in either direction on the dialog. While an outgoing INVITE is pending, it SHALL reject preparation of a further offered or offerless re-INVITE and return 491 for a crossing incoming INVITE (RFC 3261 §§14.1–14.2).

#### Scenario: Overlapping outgoing and crossing incoming requests
- **GIVEN** an outgoing re-INVITE pending on a Confirmed session
- **WHEN** the application requests a second re-INVITE and the peer sends a crossing INVITE
- **THEN** the second local request SHALL fail without a prepared INVITE
- **AND** the incoming request SHALL receive 491 while the first exchange remains pending.

#### Scenario: Attempt a local offerless INVITE while an incoming one is pending
- **GIVEN** an incoming offerless re-INVITE awaiting a final response
- **WHEN** the application tries to initiate an offerless re-INVITE on that dialog
- **THEN** the endpoint SHALL send no new INVITE while the incoming exchange is pending
- **AND** the receiving application SHALL remain able to answer the incoming INVITE.

### Requirement: Incoming INVITE overlap

A second incoming INVITE on the same dialog with a higher CSeq arriving before the final to an earlier incoming INVITE SHALL receive 500 with randomized Retry-After of 0 through 10 seconds. The earlier exchange SHALL remain pending (RFC 3261 §14.2).

#### Scenario: Peer sends a second modification before final
- **GIVEN** an incoming re-INVITE awaiting a final response
- **WHEN** another INVITE arrives on the same dialog with a higher CSeq
- **THEN** the second INVITE SHALL receive 500 with Retry-After in the inclusive range 0–10 seconds
- **AND** the first exchange SHALL remain independently answerable.

### Requirement: Retry timing after re-INVITE collision

When choosing the retry procedure in RFC 3261 §14.1 after 491, the endpoint SHALL use a single retry with a random delay in 10 ms units of 2.1 to 4 seconds for the Call-ID creator or 0 to 2 seconds for the other endpoint.

#### Scenario: Retry a modification still wanted after 491
- **GIVEN** a re-INVITE that received 491
- **WHEN** the initiating endpoint elects to retry the requested change
- **THEN** the retry SHALL follow the delay range for that endpoint's Call-ID role.

### Requirement: Cancel a pending re-INVITE

The session SHALL support cancellation of an outgoing re-INVITE separately from ending the established session. Before provisional progress it SHALL return success without a prepared request and send deferred CANCEL on first provisional progress while pending. After provisional progress it SHALL prepare CANCEL for explicit submission.

#### Scenario: Cancel after a provisional, or wait for one
- **GIVEN** a Confirmed session with a pending outgoing re-INVITE
- **WHEN** the application requests cancellation
- **THEN** it SHALL receive a prepared CANCEL if provisional progress already exists
- **AND** otherwise the session SHALL send CANCEL only if provisional progress subsequently arrives while the re-INVITE is pending.

### Requirement: Cancel an incoming modification before changes take effect

A matching CANCEL for a still-pending re-INVITE SHALL receive 200, and the INVITE SHALL receive 487 when no proposed change has taken effect. The established session and prior parameters SHALL survive and the failure ACK SHALL follow the transaction contract (RFC 3261 §9.2 and RFC 6141 §3.8).

#### Scenario: Cancel a pending modification
- **GIVEN** an incoming re-INVITE that has not effected changes and still awaits its final
- **WHEN** the matching CANCEL arrives
- **THEN** the endpoint SHALL send 200 for CANCEL and 487 for re-INVITE
- **AND** the session SHALL remain Confirmed with the prior description after the failure ACK.

### Requirement: Cancellation after executed modification

If the change has already taken effect before an inbound re-INVITE final, the server SHOULD complete the re-INVITE with success even if CANCEL arrives. An already sent success SHALL survive CANCEL and SHALL be acknowledged under the successful ACK contract (RFC 6141 §3.8).

#### Scenario: Cancellation crosses a successful modification
- **GIVEN** the proposed changes have already taken effect
- **WHEN** the matching CANCEL arrives
- **THEN** the re-INVITE SHOULD complete successfully if it is still pending, and any success already sent SHALL remain its final
- **AND** the client SHALL ACK the success on the existing dialog.

### Requirement: Dialog loss on outgoing re-INVITE

An outgoing re-INVITE ending in 481, 408 or transaction timeout SHALL trigger in-dialog BYE and Disconnected with the corresponding cause, using local cause 408 for silence. For a received failure final, the transaction ACK SHALL precede BYE (RFC 3261 §12.2.1.2).

#### Scenario: Peer returns dialog loss
- **GIVEN** a Confirmed session with a sent re-INVITE
- **WHEN** the peer responds with 481 or 408
- **THEN** the client SHALL send the failure ACK followed by BYE and report Disconnected with that received status as cause.

#### Scenario: No final to a re-INVITE
- **GIVEN** a Confirmed session with a re-INVITE and no final response
- **WHEN** the transaction expires locally
- **THEN** the endpoint SHALL send BYE without an INVITE ACK and report Disconnected with local cause 408.
