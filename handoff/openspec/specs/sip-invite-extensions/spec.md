# sip-invite-extensions Specification

## Purpose

Define reliable provisional progress, in-dialog UPDATE, and negotiated session expiration for SIP INVITE sessions, including full SDP interoperability.

## Requirements

### Requirement: Endpoint reliability advertisement

Initializing reliable provisional support SHALL advertise 100rel in the endpoint's Supported capabilities and PRACK in its Allow capabilities (RFC 3262 §§3–4, 8.1).

#### Scenario: Enable endpoint reliability
- **GIVEN** an endpoint before reliability initialization
- **WHEN** the application initializes reliable provisional support
- **THEN** the advertised endpoint capabilities SHALL include 100rel and PRACK in their respective fields.

### Requirement: Client reliability policy

With reliability initialized, initial INVITE preparation SHALL apply its own policy. A disabled session SHALL omit the 100rel option and the PRACK method. A supporting session SHALL include Supported: 100rel and Allow: PRACK. A requiring session SHALL additionally include Require: 100rel (RFC 3262 §4).

#### Scenario: Prepare initial requests under each policy
- **GIVEN** one initialized endpoint and three new client sessions
- **WHEN** disabled, support-only and require policies respectively prepare their initial INVITEs
- **THEN** the first SHALL omit both tokens, the second SHALL advertise support and PRACK, and the third SHALL additionally require 100rel.

### Requirement: Server reliability policy verification

If local policy requires 100rel and the incoming INVITE lacks it in Supported, verification SHALL reject with a prepared 421 carrying Require: 100rel. If local policy cannot honor a peer's Require: 100rel, verification SHALL reject with a prepared 420 carrying Unsupported: 100rel (RFC 3261 §§8.2.4, 21.4.16 and RFC 3262 §3).

#### Scenario: Reject unsatisfied requirements before session creation
- **GIVEN** a requiring server receiving an INVITE without Supported: 100rel and a disabled server receiving an INVITE with Require: 100rel
- **WHEN** each application verifies the request
- **THEN** the first SHALL receive the prepared 421 and the second SHALL receive the prepared 420.
- **AND** neither result SHALL require creation of a dialog or INVITE session.

### Requirement: Reliable provisional selection

Only INVITE responses 101–199 qualify for reliable progress. In the support-only server profile, a peer requirement SHALL select reliable progress and peer support alone SHALL select ordinary progress. In the requiring profile a verified supporting peer SHALL receive reliable eligible progress (RFC 3262 §3).

#### Scenario: Apply negotiated reliability to progress
- **GIVEN** verified requests for a support-only server with peer support alone and with peer requirement, and for a requiring server with peer support
- **WHEN** each application sends 100 then 183
- **THEN** all 100 responses SHALL omit Require: 100rel and RSeq.
- **AND** the support-only exchange with peer support alone SHALL send ordinary 183, while the other two SHALL send 183 with Require: 100rel and RSeq.

#### Scenario: Send progress without a remote reliability option
- **GIVEN** a support-only server and an INVITE without 100rel in Supported or Require
- **WHEN** the server sends 183
- **THEN** it SHALL send ordinary progress without Require: 100rel or RSeq.

### Requirement: Reliable response sequence numbers

A reliable provisional SHALL carry Require: 100rel, a dialog-identifying To tag, and a decimal RSeq. The first RSeq for an INVITE on a dialog SHALL be in 1 through 2147483647. Each new reliable response for that INVITE and dialog SHALL advance it by one without wrapping past 4294967295 (RFC 3262 §§3–4, 7.1–7.2 and verified errata 4600–4604).

#### Scenario: Number successive reliable responses
- **GIVEN** an INVITE with negotiated 100rel
- **WHEN** the server sends two distinct reliable provisional responses in sequence
- **THEN** the first value SHALL be in the initial range and the second SHALL be one greater.
- **AND** both SHALL identify the same dialog and original INVITE CSeq.

### Requirement: Outstanding reliable progress

The server SHALL accept submission of a second reliable provisional while the first is outstanding and defer its wire transmission until matching PRACK. The server SHOULD apply the same serialization to later reliable responses (RFC 3262 §3).

#### Scenario: Queue a second reliable response
- **GIVEN** a reliable 183 awaiting PRACK
- **WHEN** the application submits a second reliable provisional
- **THEN** submission SHALL succeed without sending that response.
- **AND** matching PRACK SHALL make the second response eligible for transmission.

### Requirement: Reliable provisional retransmission

The server SHALL retransmit outstanding reliable progress with the same response correlation fields and body, first after T1 and subsequently at doubled intervals without a T2 cap. Matching PRACK SHALL stop repetition. At 64 × T1 without matching PRACK the server SHOULD send a 5xx to a still-pending INVITE (RFC 3262 §3).

#### Scenario: Process missing acknowledgment
- **GIVEN** an outstanding reliable provisional and a peer sending no PRACK
- **WHEN** endpoint processing reaches the retransmission and timeout deadlines
- **THEN** repetitions SHALL follow the specified intervals, subject to event processing.
- **AND** the server SHOULD terminate the pending INVITE with a 5xx at 64 × T1.

#### Scenario: Observe the reliable progress timeout outcome
- **GIVEN** an INVITE session using the reliable progress timeout profile
- **WHEN** missing PRACK results in final 504 and a failure ACK follows
- **THEN** the application SHALL observe Disconnected with cause 504 and the server SHALL send no further reliable provisional response.

### Requirement: Automatic PRACK generation

The client SHALL automatically PRACK the first tagged reliable provisional and each next in-order reliable provisional per dialog and INVITE. PRACK SHALL use the dialog routing and its own CSeq and transaction branch. RAck SHALL contain the RSeq, original INVITE CSeq number and original CSeq method in that order (RFC 3262 §§4, 7.2).

#### Scenario: Acknowledge separate reliable progress
- **GIVEN** an initial INVITE and a tagged 183 establishing an early dialog with Require: 100rel and a valid RSeq
- **WHEN** the client receives that response
- **THEN** it SHALL send PRACK to the dialog target using the dialog route set and the matching RAck values.
- **AND** the PRACK SHALL use a distinct non-INVITE request transaction without completing INVITE progress.

#### Scenario: Ordinary progress includes an RSeq without a reliability requirement
- **GIVEN** a supporting client and a pending INVITE
- **WHEN** the peer sends ordinary progress or a 183 with RSeq but without Require: 100rel
- **THEN** the client SHALL send no PRACK for that response.

### Requirement: Reliable response reception order

The client SHALL generate no new PRACK for a repeated or stale reliable provisional and SHALL defer processing and acknowledgment of an ahead-of-sequence response until preceding RSeq values arrive in order (RFC 3262 §4).

#### Scenario: Receive a duplicate and a gap
- **GIVEN** a client that has acknowledged RSeq 300 for one INVITE on a dialog
- **WHEN** the peer repeats 300, sends 302, then sends 301 and repeats 302
- **THEN** the client SHALL generate no new PRACK for the repeat of 300 or for 302 while 301 is missing.
- **AND** it SHALL acknowledge 301 and 302 in order once the gap is filled.

### Requirement: PRACK matching and response

A new PRACK SHALL match an outstanding reliable response by dialog and the entire RAck tuple with case-sensitive method. A matching bodyless PRACK SHALL receive 200. A missing RAck SHALL receive 400, and a valid unmatched RAck SHALL receive 481. A rejected request SHALL leave the outstanding reliable response unchanged (RFC 3262 §§3, 7.2).

#### Scenario: Match the pending response
- **GIVEN** a pending reliable 183 and a deferred second response
- **WHEN** a bodyless in-dialog PRACK carries the exact pending RAck
- **THEN** the PRACK SHALL receive 200 and repetitions of the 183 SHALL stop.
- **AND** the second response SHALL become eligible without a required order relative to the PRACK 200.

#### Scenario: Reject invalid correlation
- **GIVEN** a reliable provisional awaiting PRACK
- **WHEN** distinct PRACK transactions omit RAck or use a wrong RSeq, INVITE CSeq number, method or dialog
- **THEN** missing RAck in the matching dialog SHALL receive 400 and each valid unmatched request SHALL receive 481.
- **AND** the pending provisional SHALL remain outstanding.

### Requirement: PRACK transaction isolation

PRACK SHALL follow ordinary non-INVITE transaction behavior, including UDP request retransmission and replay of the retained final when the same transaction retransmits. A fresh PRACK transaction for an already acknowledged RAck SHALL receive 481. A PRACK final SHALL complete its own transaction without an ACK (RFC 3262 §§3, 6).

#### Scenario: Distinguish replay from a new stale acknowledgment
- **GIVEN** a server that returned 200 to PRACK and still retains its transaction
- **WHEN** the peer retransmits that PRACK and then sends a new PRACK for the same tuple with fresh transaction identity and valid dialog CSeq
- **THEN** the retransmission SHALL receive the prior 200 and the new request SHALL receive 481.
- **AND** neither response SHALL discharge any INVITE ACK obligation.

#### Scenario: Observe PRACK transaction success during early progress
- **GIVEN** an early INVITE session with transaction notifications configured and a pending PRACK client transaction
- **WHEN** the matching 200 to PRACK arrives
- **THEN** the application SHALL observe the PRACK transaction success while the initial INVITE remains pending.

### Requirement: Successful INVITE final gating

The server SHALL defer INVITE success while a reliable provisional carrying a session description awaits acknowledgment. It MAY send INVITE success while a bodyless reliable provisional remains outstanding. Every delivered INVITE success SHALL retain its distinct dialog ACK obligation (RFC 3262 §§3, 5 and sip-invite-sessions).

#### Scenario: Submit success during reliable SDP progress
- **GIVEN** a reliable 183 containing full SDP and awaiting PRACK
- **WHEN** the application submits INVITE 200 and the peer subsequently sends the matching admissible PRACK
- **THEN** no INVITE 200 SHALL appear before that PRACK.
- **AND** the server SHALL send both successful responses without a required order, and INVITE 200 SHALL require ACK.

#### Scenario: Finish INVITE while bodyless progress awaits acknowledgment
- **GIVEN** an outstanding bodyless reliable provisional
- **WHEN** the application submits INVITE success and the peer ACKs it before sending matching PRACK
- **THEN** the server SHALL permit INVITE success and SHALL process the matching PRACK as its own transaction.

### Requirement: Reliable progress after INVITE finalization

After an INVITE final the server MUST NOT send new reliable progress for that INVITE, SHOULD stop outstanding progress retransmissions and SHALL remain ready to process outstanding PRACKs under RFC 3262 §3. Matching cancellation SHALL follow the base CANCEL and INVITE failure path.

#### Scenario: Cancel while progress awaits PRACK
- **GIVEN** a pending INVITE with a reliable provisional awaiting PRACK
- **WHEN** the server processes matching CANCEL
- **THEN** it SHALL send 200 for CANCEL and 487 for INVITE.
- **AND** it SHALL stop repeating the reliable provisional and use the INVITE failure ACK rules.

### Requirement: Negotiated SDP placement precedence

The ordinary offered INVITE, offerless INVITE and provisional preview placement rules in sip-invite-sessions SHALL apply when no reliable provisional completes the exchange. When the negotiated reliable provisional completes it, the extension placements SHALL govern while INVITE success retains its own ACK and confirmation lifecycle (RFC 3262 §5 and RFC 6337 §2).

#### Scenario: Compare an ordinary preview and a negotiated reliable answer
- **GIVEN** two offered INVITEs, one using only ordinary progress and one receiving a matching reliable answer
- **WHEN** each proceeds to success
- **THEN** the ordinary profile SHALL require the answer in INVITE success under the base preview contract.
- **AND** the completed reliable exchange SHALL allow success and ACK without SDP, with confirmation still governed by the base ACK contract.

### Requirement: Reliable answer to an INVITE offer

A reliable provisional MAY carry the full answer to an INVITE offer on its dialog. A prior ordinary preview SHALL agree with that reliable answer and SHALL not authorize a new offer. A matching PRACK MAY be bodyless when it introduces no new offer (RFC 3262 §5 and RFC 6337 §§2.2–2.4).

#### Scenario: Complete the offered INVITE exchange in reliable 183
- **GIVEN** an INVITE carrying a full offer on a negotiated reliability profile
- **WHEN** the server supplies its full answer in reliable 183
- **THEN** the client's media consumer SHALL receive the accepted answer and the client SHALL be able to acknowledge with bodyless PRACK.
- **AND** neither INVITE 200 nor its ACK SHALL require another session description for that exchange.

### Requirement: Reliable offer for an offerless INVITE

If an offerless INVITE receives reliable provisional progress, its first reliable provisional SHALL carry the full offer and the matching PRACK SHALL carry the full answer. A PRACK 2xx SHALL require no further description for that exchange (RFC 3262 §5).

#### Scenario: Exchange the delayed offer in 183 and PRACK
- **GIVEN** an offerless INVITE and negotiated reliable progress
- **WHEN** the server offers in its first reliable 183 and the client has a local answer
- **THEN** the offer SHALL be available to the answering application and the full answer SHALL be sent in matching PRACK.
- **AND** the completed exchange SHALL allow SDP-free PRACK 200, INVITE 200 and INVITE ACK.

### Requirement: New offer in received PRACK

When an otherwise eligible PRACK acknowledges the reliable answer to the INVITE offer, the receiving usage SHALL support a new full peer offer in that PRACK and place the supplied acceptable answer in its own 200 (RFC 3262 §5).

#### Scenario: Negotiate a second exchange in PRACK
- **GIVEN** a reliable 183 with a complete answer to the initial INVITE offer and no other unanswered offer
- **WHEN** the peer sends matching PRACK with a distinct full offer and the application supplies an acceptable answer
- **THEN** PRACK 200 SHALL carry the full answer for the new offer.
- **AND** the negotiation result SHALL be observable without another INVITE session confirmation.

### Requirement: Preserve newer descriptions when INVITE completes

After completion of negotiated provisional offer and answer, INVITE success and ACK SHOULD omit redundant descriptions. The session SHALL ignore redundant INVITE descriptions for that completed exchange and retain any newer active descriptions from PRACK or UPDATE (RFC 6337 §§2.2–2.4).

#### Scenario: Confirm after a subsequent early update
- **GIVEN** an early reliable exchange followed by successful offered UPDATE
- **WHEN** the original INVITE completes and its ACK is processed
- **THEN** the dialog SHALL confirm with the active descriptions established by UPDATE.
- **AND** repeated original SDP SHALL NOT reinstate the initial descriptions.

### Requirement: UPDATE capability and dialog eligibility

Either endpoint SHALL be able to send UPDATE in an early or confirmed dialog when peer support is known from Allow. Sending or receiving UPDATE SHALL neither create nor confirm a dialog. An endpoint supporting UPDATE SHOULD advertise it in initial INVITEs, reliable provisional responses carrying SDP and successful INVITE finals (RFC 3311 §§3–5).

#### Scenario: Discover UPDATE availability
- **GIVEN** an early dialog whose peer lists UPDATE in Allow
- **WHEN** the application queries peer capabilities and sends an eligible UPDATE before INVITE success
- **THEN** the peer SHALL be reported as supporting UPDATE and the UPDATE SHALL run on that dialog.
- **AND** UPDATE success SHALL leave INVITE confirmation pending.

#### Scenario: Distinguish absent Allow from an explicit method list
- **GIVEN** a dialog without learned peer Allow and another with applicable peer Allow omitting UPDATE
- **WHEN** support is queried
- **THEN** absent Allow SHALL leave support unknown and the explicit omission SHALL report unsupported under sip-dialogs.

### Requirement: Offered UPDATE operation

The application SHALL be able to prepare an offered UPDATE with a live eligible dialog, a full local offer and optional replacement local Contact. Preparation SHALL return the request or an error. Submitting the prepared request SHALL start a non-INVITE transaction whose successful media answer is carried in its own 200 (RFC 3311 §§5.1–5.3).

#### Scenario: Renegotiate in a confirmed dialog
- **GIVEN** a confirmed dialog with UPDATE support and no unanswered offer
- **WHEN** the application prepares and sends UPDATE with a full offer and the peer accepts with a full answer
- **THEN** the request and its 200 SHALL carry the complete offer and answer respectively.
- **AND** completion SHALL be observable in the transaction notification without sending ACK or repeating Confirmed.

### Requirement: Bodyless UPDATE

A bodyless UPDATE sent using the in-dialog request interface SHALL open no offer/answer exchange. A receiver able to process it immediately SHALL answer with bodyless 200, even with an outstanding offer, subject to the separate pending incoming UPDATE rule (RFC 3311 §5.2).

#### Scenario: Refresh with an unrelated unanswered offer
- **GIVEN** an endpoint with an outstanding local offer and no pending incoming UPDATE
- **WHEN** the peer sends an admissible bodyless UPDATE
- **THEN** the endpoint SHALL respond with bodyless 200 without offer or media completion notifications.
- **AND** the existing pending offer and active descriptions SHALL remain in effect.

### Requirement: Early UPDATE offer eligibility

An early caller SHALL start an offered UPDATE only after receiving the reliable answer to its INVITE offer or sending the answer to a reliable offer in matching PRACK. An early callee SHALL first receive matching PRACK for its reliable answer or the answer to its reliable offer. Unanswered offers in other exchanges SHALL block new offers (RFC 3311 §5.1).

#### Scenario: Offer after justified early progress
- **GIVEN** an early dialog with peer UPDATE support
- **WHEN** an endpoint attempts an offered UPDATE before and then after completing the applicable reliable offer/answer and PRACK steps for its role
- **THEN** the first preparation SHALL fail and the second SHALL succeed if no other offer is pending.

#### Scenario: Receive only an ordinary preview
- **GIVEN** an offered initial INVITE and an ordinary answer preview in an early dialog with peer UPDATE support
- **WHEN** the caller attempts to originate an offered UPDATE before the initial offer is resolved reliably
- **THEN** the usage SHALL reject preparation without replacing the initial offer.

### Requirement: New local offer exclusion

Preparing an offered UPDATE or re-INVITE SHALL fail if a local or remote offer is unresolved on the dialog. Any rejection SHALL preserve the pending exchange and leave it independently answerable (RFC 3264 §4 and RFC 3311 §5.1).

#### Scenario: Attempt new offers while UPDATE awaits its answer
- **GIVEN** an outgoing offered UPDATE awaiting its answer
- **WHEN** the application attempts a new offered UPDATE or offered re-INVITE on that dialog
- **THEN** both new offers SHALL be rejected and the original UPDATE SHALL still be able to complete with its own answer.

### Requirement: Incoming offer collision with local offer

An offered UPDATE received while a local offer is unanswered SHALL receive 491 once it passes the incoming UPDATE overlap check. An offered re-INVITE crossing an outgoing offered UPDATE SHALL also receive 491. The rejected offer SHALL neither invoke an offer notification nor displace the outstanding exchange (RFC 3311 §5.2 and RFC 6337 §4.3).

#### Scenario: Cross a local offer
- **GIVEN** a local unanswered offer in an initial INVITE, re-INVITE or UPDATE and no earlier incoming UPDATE awaiting a final
- **WHEN** an offered UPDATE arrives on the same dialog
- **THEN** the incoming request SHALL receive 491 and the first offer SHALL remain pending.

#### Scenario: Cross a local UPDATE with offered re-INVITE
- **GIVEN** a local offered UPDATE without a final
- **WHEN** an offered re-INVITE arrives on the same dialog
- **THEN** the peer SHALL receive 491 and the UPDATE offer SHALL remain answerable.

### Requirement: Incoming offer collision with remote offer

An otherwise eligible offered UPDATE received while an earlier received offer awaits an answer SHALL receive 500 with a random Retry-After from 0 to 10 seconds inclusive. The rejected offer SHALL not reach the application offer callback or replace the earlier offer (RFC 3311 §5.2).

#### Scenario: Receive an offered UPDATE before answering a peer offer
- **GIVEN** a dialog with a previously received unanswered offer in another exchange
- **WHEN** a new offered UPDATE arrives on that dialog
- **THEN** it SHALL receive 500 with Retry-After in the given range.
- **AND** the existing offer SHALL remain pending and the active descriptions SHALL be preserved.

### Requirement: Overlapping incoming UPDATE transactions

A distinct incoming UPDATE received before the final response to an earlier incoming UPDATE on the same dialog SHALL receive 500 with a random Retry-After from 0 to 10 seconds inclusive. This check SHALL precede evaluation of any offer collision. A retransmission of the original transaction SHALL use non-INVITE handling without repeating offer processing or target refresh (RFC 3311 §5.2).

#### Scenario: Distinguish duplicate traffic from a second bodyless UPDATE
- **GIVEN** an incoming UPDATE awaiting a final response
- **WHEN** the peer retransmits it and then submits a distinct bodyless UPDATE on the same dialog
- **THEN** the retransmission SHALL follow the original transaction state and the distinct request SHALL receive 500 with Retry-After.
- **AND** the original request SHALL remain eligible for its own final.

#### Scenario: An offered UPDATE overlaps a bodyless request and a local offer
- **GIVEN** a dialog with an unanswered local offer and an earlier incoming bodyless UPDATE awaiting its final response
- **WHEN** a distinct incoming UPDATE offers a new description
- **THEN** the new UPDATE SHALL receive 500 with Retry-After in the given range.
- **AND** the earlier bodyless UPDATE SHALL remain answerable and the local offer SHALL remain pending.

### Requirement: Receiving an admissible UPDATE offer

The receiving usage SHALL expose an admissible UPDATE offer through the session offer notification, account for SDP version and changes, and send an acceptable answer promptly in 200. Successful negotiation SHALL be observable through the media completion notification. The offer requires no re-INVITE takeover (RFC 3311 §5.2 and RFC 3264 §8).

#### Scenario: Supply the answer through the offer notification
- **GIVEN** a live dialog, no unresolved offers and a configured offer callback
- **WHEN** the peer sends an admissible UPDATE offer and the application supplies an acceptable answer
- **THEN** the callback SHALL expose that offer and the resulting 200 SHALL contain the answer.
- **AND** media completion SHALL be observable without an UPDATE ACK or a fresh Confirmed event.

### Requirement: Rejecting an unacceptable UPDATE offer

The receiver SHALL support rejecting an unacceptable UPDATE offer with 488 and SHOULD include Warning. If prompt handling would require user input, it SHOULD send 504. Rejection SHALL preserve the active descriptions (RFC 3311 §5.2).

#### Scenario: Reject the proposed media change
- **GIVEN** active descriptions and an incoming offered UPDATE that the application cannot accept
- **WHEN** the receiver rejects the exchange with 488
- **THEN** the peer SHALL receive 488 and the prior active descriptions SHALL remain in use.

### Requirement: UPDATE offer completion isolation

A final response SHALL affect only its associated UPDATE exchange. An ordinary failure SHALL release the associated offer while preserving previous active descriptions. A 2xx without the required answer MUST NOT report a successful media change (RFC 3311 §§5.2–5.3).

#### Scenario: Complete one UPDATE with a non-success response
- **GIVEN** a confirmed dialog with an outgoing offered UPDATE
- **WHEN** the peer responds 488 and a later eligible UPDATE is attempted
- **THEN** the old active descriptions SHALL remain and the later offer SHALL be allowed to proceed.

#### Scenario: Receive a bodyless success to an offered UPDATE
- **GIVEN** an UPDATE with a pending offer
- **WHEN** the peer sends a matching 200 without the required answer
- **THEN** the transaction result SHALL be distinguishable from media completion and no successful media change SHALL be reported.

### Requirement: UPDATE terminal dialog failures

A received 408 or 481 or an UPDATE client transaction timeout SHALL lead to dialog termination under RFC 3311 §5.3 and RFC 3261 §12.2.1.2. A local timeout SHALL generate no SIP 408 under RFC 4320 §4.2.

#### Scenario: End a dialog on a terminal UPDATE outcome
- **GIVEN** an existing dialog with an outgoing UPDATE
- **WHEN** it receives 481 or 408, or reaches the client transaction deadline without a final
- **THEN** the usage SHALL terminate the affected dialog rather than preserving it as for an ordinary 488.

### Requirement: Optional UPDATE retry after collision

An endpoint MAY retry an UPDATE once after 491 if the dialog remains active and the modification is still desired. It SHALL choose a random delay in 10 ms units from 2.1 through 4 seconds for the Call-ID creator or 0 through 2 seconds for the other endpoint (RFC 3311 §5.3).

#### Scenario: Retry a desired change
- **GIVEN** an UPDATE completed with 491 and a policy choosing to retry the still-desired change
- **WHEN** the endpoint retries as the Call-ID creator or its peer
- **THEN** the retry SHALL be a new transaction after a delay in the corresponding range.
- **AND** a 491 to that retry SHALL initiate no further retry of the same exchange.

### Requirement: UPDATE target refresh

UPDATE and its successful final SHALL carry Contact and apply the existing dialog target-refresh contract without changing the route set. A rejected refresh before completion SHALL preserve the prior remote target. If the INVITE UAS refreshes its local Contact through UPDATE while INVITE remains pending, INVITE success SHALL use the refreshed Contact (RFC 3311 §§5.1–5.2 and RFC 6141 §§4.4–4.9).

#### Scenario: Refresh an early dialog's target
- **GIVEN** a pending INVITE and an early dialog supporting UPDATE
- **WHEN** the INVITE UAS completes target refresh by UPDATE with a replacement local Contact and then accepts INVITE
- **THEN** subsequent eligible requests SHALL follow the refreshed target and existing route set.
- **AND** the INVITE 2xx SHALL carry the replacement Contact.

#### Scenario: Reject a proposed target change
- **GIVEN** a confirmed dialog with a known remote target
- **WHEN** the receiver rejects an UPDATE before accepting its proposed Contact
- **THEN** a subsequent routed request SHALL still use the prior target.

#### Scenario: Refresh the target from an UPDATE response
- **GIVEN** a confirmed dialog using a known route set and an outgoing eligible bodyless UPDATE
- **WHEN** the successful response advertises a replacement peer Contact
- **THEN** a subsequent routed request SHALL use the updated remote target and the same route set.
- **AND** no offer/answer exchange SHALL result from the Contact change.

### Requirement: Session timer policy and settings

On an endpoint with session timers initialized, the INVITE usage SHALL expose per-session choices for timer support, required peer support and local fallback with timer support. Its default minimum and proposal SHALL be 90 and 1800 seconds respectively. Configuration SHALL reject a minimum below 90 or a proposal below the configured minimum (RFC 4028 §§4–5).

#### Scenario: Compare default and explicitly selected intervals
- **GIVEN** timer support enabled for two sessions
- **WHEN** one uses implicit defaults and the other explicitly selects 90 and 1800
- **THEN** both SHALL prepare the same minimum and proposed interval.

#### Scenario: Reject invalid interval settings
- **GIVEN** a session configuration input in seconds
- **WHEN** the minimum is 89 or the proposal is below the effective minimum
- **THEN** configuration SHALL report invalid settings.

### Requirement: Initial timer advertisement and proposal

A timer-supporting requester SHALL advertise timer in Supported on requests other than ACK. With timers enabled for initial INVITE, the client SHALL send its Min-SE and proposal in Session-Expires, leaving the refresher choice open by default. A requiring policy SHALL also send Require: timer (RFC 4028 §§7.1, 7.4).

#### Scenario: Prepare a required timer proposal
- **GIVEN** a requiring client with minimum 120 seconds and proposed interval 1800 seconds
- **WHEN** the client prepares an initial INVITE with no explicit refresher selection
- **THEN** it SHALL advertise and require timer and SHALL include Min-SE 120 and Session-Expires 1800 without a refresher selection.

### Requirement: Required timer verification

A server requiring timer support SHALL reject an incoming initial INVITE without timer in Supported using a prepared 421 with Require: timer. A server unable to honor a peer's timer requirement SHALL use 420 with Unsupported: timer (RFC 3261 §§8.2.2.3, 8.2.4, 21.4.16).

#### Scenario: Reject before creating a session
- **GIVEN** a server requiring timers and an incoming initial INVITE without timer in Supported
- **WHEN** the application verifies the request
- **THEN** verification SHALL return a prepared 421 identifying timer without establishing an INVITE session.

### Requirement: Session timer field interpretation

Session-Expires and its compact spelling x SHALL convey the interval in decimal seconds on INVITE, UPDATE and their 2xx. Min-SE SHALL convey a decimal minimum of at least 90 seconds, defaulting to 90 if absent from the request. Min-SE SHALL appear in 422 and no other response. Session-Expires SHALL have no implicit negotiated interval (RFC 4028 §§4–6).

#### Scenario: Negotiate using the compact field
- **GIVEN** a supporting server permitting a 120-second interval
- **WHEN** a supported INVITE proposes that interval using x without Min-SE
- **THEN** the server SHALL recognize a 120-second proposal subject to the 90-second default request minimum.

### Requirement: Accepted timer interval

A supporting responder SHALL accept an eligible proposed timer interval unchanged or reduce it within the applicable request minimum and local policy. It MAY propose an interval in success when the requester omitted Session-Expires. It SHALL NOT increase an offered interval in success (RFC 4028 §9).

#### Scenario: Accept a permitted interval
- **GIVEN** a supporting UAS and a valid request proposing 180 seconds with a minimum of 120 seconds
- **WHEN** the UAS accepts the proposal without reduction
- **THEN** its timer-enabled success SHALL carry Session-Expires 180.

### Requirement: Refresher selection and interpretation

A timer-enabled success SHALL specify one refresher. A supporting UAS SHALL honor an eligible explicit role and MAY select either eligible side if a supporting peer omitted the role, with the requester selected in the default accepted-proposal profile. With an unsupported requester only the UAS may refresh. Roles SHALL identify requester and responder of the current exchange (RFC 4028 §§7.2, 7.4, 9 and verified erratum 632).

#### Scenario: Apply role relative to a new requester
- **GIVEN** a dialog whose original INVITE selected the original callee to refresh
- **WHEN** that callee originates a refresh and the successful negotiation names uac
- **THEN** the same endpoint SHALL remain the refresher because it initiated the refresh.

#### Scenario: Select a role for an open proposal
- **GIVEN** a supporting peer with an acceptable proposal and no refresher parameter
- **WHEN** the UAS accepts using the default selection profile
- **THEN** the 2xx SHALL name uac as the refresher.

### Requirement: Timer requirement on negotiated success

A negotiated success SHALL carry Require: timer when its requester is selected as refresher. With a supporting requester and responder selected as refresher, the success SHOULD carry Require: timer (RFC 4028 §9).

#### Scenario: Indicate the required extension to the requester
- **GIVEN** a supporting requester selected as the refresher
- **WHEN** the responder sends successful timer negotiation
- **THEN** the response SHALL include Require: timer and Session-Expires with refresher=uac.

### Requirement: Tolerance of omitted refresher in initial success

In the tolerating client profile, a valid Session-Expires interval in an initial success with missing refresher SHALL select the original client as the refresher (RFC 4028 §§7.2, 9).

#### Scenario: Accept a nonconforming initial timer success
- **GIVEN** an enabled supporting client with a pending initial timer proposal
- **WHEN** the peer returns successful negotiation with an acceptable interval and no refresher
- **THEN** the client SHALL establish the session and schedule its own refresh.

### Requirement: Success without a negotiated session timer

In the optional profile a successful INVITE or UPDATE without Session-Expires SHALL leave expiration inactive, including after a prior active timer. If a peer accepts the initial INVITE without Session-Expires and local fallback is enabled with timer support, the client SHALL schedule local refresh using its proposed interval (RFC 4028 §§7.2, 9).

#### Scenario: Compare optional support with local fallback
- **GIVEN** an optional client and a timer-supporting fallback client proposing the same interval
- **WHEN** each peer accepts without Session-Expires
- **THEN** both sessions SHALL be able to establish.
- **AND** only the fallback client SHALL schedule its own refresh at the offered interval's refresh point.

#### Scenario: Deactivate expiration after a successful refresh
- **GIVEN** an optional timer profile with a scheduled local refresh
- **WHEN** that refresh succeeds without Session-Expires
- **THEN** the usage SHALL deactivate expiration and send no subsequent periodic refresh while the profile remains inactive.

### Requirement: Minimum interval rejection

A timer-enabled server SHALL allow the application to obtain an unsent 422 with the acceptable Min-SE when the first response preparation detects a proposal below local policy. The 422 SHALL identify a minimum of at least 90 seconds (RFC 4028 §§5–6, 9).

#### Scenario: Reject the initial proposal below policy
- **GIVEN** an initial INVITE with Min-SE and Session-Expires at 90 and a local minimum of 120
- **WHEN** the application prepares its first response and then submits the returned 422
- **THEN** preparation SHALL report rejection and supply an unsent 422 with Min-SE 120.
- **AND** sending it SHALL use the INVITE failure transaction and report Disconnected with cause 422 on the rejected usage.

### Requirement: Effective minimum after interval feedback

After learning Min-SE, later applicable INVITE or UPDATE refresh requests SHALL send Min-SE with the highest learned value, which local policy MAY raise. Before establishment use 422 feedback with the same INVITE Call-ID. After establishment use 422 feedback and incoming refresh Min-SE from that dialog. A proposed interval SHALL meet the emitted minimum (RFC 4028 §§7.3–7.4).

#### Scenario: Raise a proposal to the received minimum
- **GIVEN** a client with minimum and proposed interval of 90 seconds
- **WHEN** it retries after 422 with Min-SE 120
- **THEN** the retry SHALL include Min-SE and Session-Expires of at least 120 seconds.
- **AND** an unrelated dialog SHALL retain its own effective minimum.

#### Scenario: Retain the learned minimum after the corrected refresh succeeds
- **GIVEN** a confirmed dialog learning Min-SE 120 from a 422, then completing its corrected refresh successfully, and a second dialog with its own 90-second minimum
- **WHEN** the first dialog later receives a peer refresh with Min-SE 150 and both dialogs prepare their next scheduled refreshes
- **THEN** the first dialog SHALL send Min-SE 150 or its greater local policy minimum and use a compliant proposal.
- **AND** the second dialog's refresh SHALL remain governed by its own minimum.

### Requirement: Initial INVITE retry after 422

In the supported initial timer retry profile, a qualifying initial 422 SHALL receive the original transaction ACK and prompt a fresh INVITE transaction with the same Call-ID, untagged To and higher CSeq. A second 422 for the retry SHALL end that initial usage with Disconnected cause 422 (RFC 4028 §§7.3–7.4 and verified erratum 1681).

#### Scenario: Retry and establish
- **GIVEN** an initial supporting attempt rejected with an applicable higher Min-SE
- **WHEN** the peer accepts the corrected INVITE
- **THEN** the initial 422 SHALL be acknowledged and the retry SHALL use fresh transaction identity and corrected headers.
- **AND** success on the retry SHALL follow the normal INVITE ACK lifecycle.

#### Scenario: Receive a second 422
- **GIVEN** a fresh initial retry sent after the first 422
- **WHEN** the peer rejects the retry with another 422
- **THEN** the failure SHALL be acknowledged and the usage SHALL report Disconnected with cause 422.

### Requirement: Scheduled UPDATE retry after 422

In the supported scheduled UPDATE refresh profile, a qualifying 422 SHALL prompt a new UPDATE on the same dialog without waiting for the next scheduled refresh, using higher CSeq and corrected timer fields. Successful retry SHALL leave the session Confirmed (RFC 4028 §§7.3–7.4, 10).

#### Scenario: Correct the timer on an existing dialog
- **GIVEN** a negotiated dialog with a scheduled UPDATE outstanding
- **WHEN** the peer sends 422 with a higher minimum, then accepts the corrected UPDATE
- **THEN** the peer SHALL observe a fresh UPDATE on the same dialog with higher CSeq and revised headers.
- **AND** the usage SHALL remain Confirmed without an UPDATE ACK.

### Requirement: Session timer expiration reference

The active interval and refresher SHALL belong to the negotiated dialog. Expiration SHALL run from receipt of the latest qualifying successful INVITE or UPDATE response at the requester and from transmission at the responder. A pending attempt or non-success SHALL NOT reset expiration (RFC 4028 §§7.2, 7.4, 9–10).

#### Scenario: Rearm from successful peer UPDATE
- **GIVEN** a 90-second interval with the peer responsible for refreshing
- **WHEN** a bodyless peer UPDATE successfully refreshes the session 20 seconds after the last success
- **THEN** the responder SHALL measure the new interval from its UPDATE success and leave the initial INVITE session established.

### Requirement: Scheduled refresh timing

A responsible local endpoint SHALL refresh before expiration and SHOULD send at half the current interval. A successful refresh carrying a negotiated interval SHALL again schedule maintenance according to the new interval and role (RFC 4028 §§7.4, 9–10).

#### Scenario: Refresh and rearm at the half interval
- **GIVEN** a successful negotiation for a 90-second interval with local refresher
- **WHEN** processing reaches the half-interval point and the peer accepts that refresh with the same interval and role
- **THEN** the local endpoint SHOULD send the refresh about 45 seconds after the previous success, subject to event processing.
- **AND** it SHALL schedule maintenance from the latest success.

### Requirement: Scheduled refresh method and description

A scheduled refresh SHALL use bodyless UPDATE when peer UPDATE support is known and an offered in-dialog re-INVITE otherwise. Outside active trickling, an unchanged full offer SHALL preserve the origin session identifier and version. During active trickling, the refresh offer SHALL follow the subsequent SDP contract in sip-nat-integration. Each exchange SHALL follow its own response and ACK rules (RFC 4028 §§7.4, 10 and RFC 3264 §8).

#### Scenario: Choose UPDATE when advertised
- **GIVEN** a local refresher and peer Allow listing UPDATE
- **WHEN** the scheduled refresh becomes due, including during active trickling
- **THEN** the established dialog SHALL send a bodyless UPDATE and its successful final SHALL require no ACK
- **AND** the bodyless refresh SHALL leave the SDP origin version unchanged.

#### Scenario: Choose offered re-INVITE without known UPDATE support
- **GIVEN** a local refresher, an unchanged active local description, no active trickling, and no advertised UPDATE from the peer
- **WHEN** the scheduled refresh becomes due and its re-INVITE succeeds
- **THEN** the re-INVITE SHALL carry the unchanged full offer with unchanged origin identifier and version
- **AND** the matching 2xx SHALL be acknowledged under the dialog ACK contract.

### Requirement: Outgoing refresh timer fields

A subsequent timer refresh SHALL maintain applicable timer advertisement and requirement policy and carry learned Min-SE under the effective-minimum contract. It SHOULD propose the larger of the current interval and effective minimum and express the current refresher relative to the refresh transaction. A successful negotiation MAY reassign the refresher (RFC 4028 §§7.4, 10).

#### Scenario: Preserve the maintenance role in a refresh
- **GIVEN** an active timer and a local refresher that was the responder for the original INVITE
- **WHEN** the local endpoint prepares its scheduled refresh
- **THEN** the request SHOULD indicate uac for the current refresher and SHALL apply its timer policy to the request.

### Requirement: Missing remote refresh

A non-refresher receiving no successful refresh SHOULD send in-dialog BYE before expiration with a lead of the lesser of 32 seconds and one third of the negotiated interval. The observed expiry profile SHALL expose Disconnected cause 408 and SIP Reason cause 408 on the BYE (RFC 4028 §10 and RFC 3326 §2).

#### Scenario: No remote refresh at a 90-second interval
- **GIVEN** a successful negotiation for 90 seconds with the peer responsible for refresh
- **WHEN** the peer sends no refresh and the maintenance deadline is processed
- **THEN** the endpoint SHOULD send BYE at approximately 60 seconds after the last success.
- **AND** in the expiry profile it SHALL report Disconnected with cause 408 and carry that cause in the BYE Reason field.

### Requirement: Terminal scheduled refresh failure

The refresher SHALL send in-dialog BYE on refresh transaction timeout or received 408 or 481. In the enabled scheduled UPDATE profile, timeout and 481 SHALL produce one Disconnected event and the BYE SHALL carry the respective failure cause in SIP Reason (RFC 4028 §10 and RFC 3326 §2).

#### Scenario: Scheduled UPDATE never completes
- **GIVEN** an enabled timer negotiated with local refresher and a scheduled UPDATE
- **WHEN** the client transaction times out
- **THEN** the endpoint SHALL send BYE with SIP Reason cause 408 and report one Disconnected with cause 408.

#### Scenario: Scheduled refresh receives terminal failure
- **GIVEN** an enabled local refresher with a scheduled request pending
- **WHEN** a final 408 or 481 arrives
- **THEN** the endpoint SHALL send BYE.
- **AND** for scheduled UPDATE receiving 481 it SHALL send SIP Reason cause 481 and report one Disconnected with cause 481.

### Requirement: Timer cancellation and session cleanup

The application SHALL be able to stop timer activity without ending the established dialog. Session termination SHALL end remaining timer activity and UPDATE eligibility under the INVITE session lifetime contract.

#### Scenario: Stop refresh scheduling while Confirmed
- **GIVEN** an established local-refresher session with a scheduled refresh
- **WHEN** the application stops timer activity and processing passes the refresh deadline
- **THEN** the endpoint SHALL send no scheduled refresh and the session SHALL remain Confirmed.
- **AND** a later peer BYE SHALL use ordinary termination handling.

### Requirement: Refresh transaction notifications

Successful refreshes SHALL be observable through the INVITE usage's ordinary transaction notifications without repeating Confirmed. For offered refreshes, the offer/answer result SHALL be available independently of transaction completion.

#### Scenario: Observe success of scheduled bodyless UPDATE
- **GIVEN** a confirmed local-refresher session with transaction notifications configured
- **WHEN** a scheduled bodyless UPDATE receives 200
- **THEN** the application SHALL observe the UPDATE transaction success and no additional Confirmed or media completion notification.

### Requirement: Full SDP interoperability for reliable progress

For valid full session descriptions in the supported reliable 183 and PRACK placements, the usage SHALL consume documents serialized by Pion SDP v3.0.20 and emit complete documents parseable by it. The exchange SHALL preserve relevant origin, effective connection, media transport, audio payload, port and direction semantics subject to negotiation (RFC 8866 §5 and RFC 3264 §§5–6).

#### Scenario: Use Pion for reliable answers and late offers
- **GIVEN** a Pion SDP v3.0.20 peer and a full SDP session offered in INVITE or first offered in 183
- **WHEN** each endpoint takes the offering and answering roles in the corresponding placement
- **THEN** the media consumer SHALL receive the full semantic offer or answer in reliable 183 and, for the late offer, its answer in PRACK.
- **AND** the receiving endpoint SHALL parse the expected negotiated media values without requiring SDP in the eventual INVITE 200 or ACK.

#### Scenario: Answer a distinct Pion offer received in PRACK
- **GIVEN** a reliable 183 that answered the original offer
- **WHEN** a Pion peer sends matching PRACK carrying a valid new full offer with updated origin version and media port
- **THEN** the media consumer SHALL receive those changes and Pion SHALL parse the full answer in PRACK 200.
- **AND** completion of this exchange SHALL remain separate from completion of INVITE.

### Requirement: Full SDP interoperability for UPDATE

A valid full offer and answer for UPDATE SHALL interoperate with Pion SDP v3.0.20 in both directions in early and confirmed dialogs. The early profile SHALL first complete the applicable reliable offer/answer and PRACK exchange (RFC 3311 §5 and RFC 3264 §8).

#### Scenario: Change active media with Pion in either dialog phase
- **GIVEN** a peer using Pion SDP v3.0.20 and an eligible early or confirmed dialog
- **WHEN** either side sends a valid full UPDATE offer with new origin version and media port and the recipient accepts
- **THEN** the offered and answered documents SHALL be consumed with the applicable negotiated media semantics in UPDATE and its 200.
- **AND** UPDATE SHALL produce no ACK or additional initial-session confirmation.

### Requirement: Full SDP interoperability for scheduled re-INVITE

A timer-driven re-INVITE in a confirmed dialog without known peer UPDATE support SHALL convey a full offer parseable by Pion SDP v3.0.20 and accept the supported full Pion answer in the refresh 200. During active trickling, the full offer SHALL reflect the previously trickled local candidates and advance the origin version as required by sip-nat-integration (RFC 4028 §10, RFC 3264 §8 and RFC 8840 §§3.2, 4.2).

#### Scenario: Refresh a Pion peer without advertised UPDATE
- **GIVEN** a 90-second active interval with local refresher, a confirmed Pion peer without advertised UPDATE, no active trickling, and no local description changes since the initial offer
- **WHEN** the endpoint sends the scheduled half-interval re-INVITE and the peer accepts with its full SDP answer
- **THEN** Pion SHALL parse the initial and refresh offers and recover the same origin identifier and version, effective connection and relevant media transport, payload, port and direction semantics
- **AND** the usage SHALL consume the Pion answer, ACK the refresh 200 and remain Confirmed.

#### Scenario: Refresh a Pion peer during active trickling
- **GIVEN** a confirmed dialog with a local refresher, no known peer UPDATE support, and a continuing ICE generation with local origin identifier S and version V in the previous full offer
- **AND** candidate INFO has reported additional local candidates while codecs, ports and direction have stayed unchanged
- **WHEN** the timer-driven re-INVITE becomes due during active trickling and the peer accepts with its full Pion SDP answer
- **THEN** Pion SHALL parse the refresh offer with origin identifier S, version V plus one, and all previously trickled local candidates on their corresponding media sections for the same generation
- **AND** candidate information already delivered for that generation SHALL remain associated with the existing media state without a second candidate delivery
- **AND** the usage SHALL consume the Pion answer, ACK the refresh 200 and remain Confirmed.
