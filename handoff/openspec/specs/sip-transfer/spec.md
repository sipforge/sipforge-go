# sip-transfer Specification

## Purpose

Define SIP REFER and its implicit result subscription, and the Replaces extension used to select an existing INVITE dialog for replacement. The application supplies the transfer policy and selects the referenced action.

## Requirements

### Requirement: REFER capability

An endpoint with the transfer profile enabled SHALL advertise REFER in its supported methods and provide the refer event usage.

#### Scenario: Enable transfer signaling

- **WHEN** transfer signaling is enabled on an endpoint
- **THEN** its Allow capability SHALL include REFER
- **AND** the application SHALL be able to create a refer event usage.

### Requirement: REFER preparation and submission

The application SHALL supply the recipient and the referenced resource independently. The transfer operation SHALL prepare the REFER on the supplied dialog for separate submission, using its routing and transaction contracts.

#### Scenario: Address a transfer request

- **GIVEN** a dialog targeting the recipient and a different application-supplied Refer-To URI
- **WHEN** the application prepares a REFER
- **THEN** the request SHALL follow the supplied dialog's routing and carry the referenced resource in Refer-To
- **AND** signaling SHALL begin only on submission.

### Requirement: Refer-To field form

An initial REFER SHALL contain a single Refer-To value and a single Contact value. Refer-To SHALL use name-address form for a URI containing a literal comma, semicolon or question mark. The receiver SHALL recognize the compact name `r` (RFC 3515 §§2–2.4.2, RFC 8217 §§3–4).

#### Scenario: Convey an attended transfer URI

- **WHEN** REFER is generated for a Refer-To URI containing a header query
- **THEN** the URI SHALL appear within angle brackets in one Refer-To value
- **AND** the request SHALL contain one Contact value.

#### Scenario: Receive the compact field

- **WHEN** a REFER carries a single valid `r` field
- **THEN** the responding UA SHALL treat its value as Refer-To.

### Requirement: Refer-To cardinality rejection

A responding REFER UA SHALL return 400 when the request contains zero or multiple Refer-To values (RFC 3515 §2.4.2).

#### Scenario: Receive missing or duplicate Refer-To

- **WHEN** the acting UA receives a REFER without Refer-To, or one with both Refer-To and its compact equivalent
- **THEN** it SHALL return 400.

### Requirement: REFER report media offer

A prepared REFER in the implicit subscription profile SHALL offer `message/sipfrag` in Accept. A version parameter for the SIP/2.0 fragment profile, if included, SHALL equal `2.0` (RFC 3420 §5).

#### Scenario: Prepare a REFER expecting transfer reports

- **WHEN** a REFER is prepared in the implicit subscription profile
- **THEN** Accept SHALL offer `message/sipfrag`, with version `2.0` if a version is included.

### Requirement: REFER dialog selection

A potentially subscription-creating REFER to a peer that provided a GRUU Contact SHALL use a new dialog. The profile MAY reuse the existing dialog for a legacy peer without a GRUU Contact. The caller supplies the target and selects the applicable profile. A proposal to suppress subscription does not guarantee its absence (RFC 7647 §4).

#### Scenario: Send to a peer using GRUU

- **GIVEN** an existing dialog whose peer Contact is a GRUU
- **WHEN** the sender prepares a REFER that might create a subscription
- **THEN** it SHALL be an out-of-dialog request with no To tag, including when it proposes suppression via Refer-Sub.

#### Scenario: Reuse a legacy dialog

- **GIVEN** an existing dialog whose legacy peer Contact has no GRUU
- **WHEN** the application selects legacy dialog reuse
- **THEN** the request SHALL inherit the dialog's identity, route set and sequence handling.

### Requirement: Target-Dialog association for REFER

When associating an out-of-dialog REFER with an existing call under RFC 7647, the UA SHALL use Target-Dialog. Its local and remote tags identify the parties from the recipient's perspective. The accepting UA SHALL process that field under RFC 4538 §§3–4.

#### Scenario: Identify a call in a separate REFER dialog

- **GIVEN** a call identified by its Call-ID and by its local and remote tags at the REFER recipient
- **WHEN** a separate REFER identifies that call
- **THEN** its Target-Dialog SHALL carry the call identity and the tags in the recipient's orientation
- **AND** a mismatch or incomplete tag pair SHALL be insufficient for authorization through that field.

### Requirement: Contact on REFER acceptance

An accepting REFER responder SHALL include a Contact in its success response. In the RFC 7647 notifier profile that Contact SHALL be a GRUU supplied for the subscription.

#### Scenario: Accept with a supplied GRUU

- **WHEN** a notifier in the RFC 7647 profile accepts an implicitly subscribing REFER using a provided GRUU
- **THEN** the success response SHALL include that GRUU as Contact.

### Requirement: REFER acceptance response

A UA accepting REFER SHALL send 200 before the transaction expires. A client SHALL treat received 202 as 200 for acceptance while exposing the actual transaction response code (RFC 7647 §5).

#### Scenario: Interoperate with legacy acceptance

- **WHEN** a peer sends 202 to REFER
- **THEN** the client SHALL accept the REFER for subscription purposes
- **AND** the transaction result SHALL expose 202.

#### Scenario: Generate acceptance

- **WHEN** the UA accepts a REFER
- **THEN** its successful response SHALL be 200.

### Requirement: REFER acceptance and action outcome

The implicit refer subscription SHALL distinguish the REFER transaction outcome from the referenced action. An unsuccessful final REFER transaction SHALL end an unestablished attempt and expose its transaction outcome.

#### Scenario: Accept before any progress report

- **WHEN** a REFER receives 200 before any matching NOTIFY
- **THEN** the acceptance SHALL be observable
- **AND** no success of the referred action SHALL be inferred.

#### Scenario: Refuse the initial transfer request

- **GIVEN** an unestablished transfer attempt
- **WHEN** its REFER ends with 403
- **THEN** the attempt SHALL terminate and report 403 as the REFER outcome without requiring a transfer result.

### Requirement: Application control of the referenced action

Approval of the Refer-To URI and action on it belong to the application. Sending or accepting REFER SHALL leave the original call and referred action unchanged until the application acts. An optional REFER request body SHALL have no default transfer semantics (RFC 3515 §§2.3–2.4.3).

#### Scenario: Accept while approval for the action is pending

- **WHEN** a REFER is accepted before the application authorizes its Refer-To URI
- **THEN** acceptance SHALL neither contact the referenced resource nor terminate the original call.

### Requirement: Initial refer notification

Accepting a REFER under the implicit subscription profile SHALL create the refer subscription. The notifier application SHALL initiate an immediate NOTIFY using the notification operation. The subscriber SHALL accept a valid matching initial NOTIFY before the REFER transaction receives its final response (RFC 3515 §2.4.4).

#### Scenario: Receive the first notification before acceptance arrives

- **GIVEN** an outstanding REFER with an implicit subscription
- **WHEN** a matching active NOTIFY containing a progress report arrives before the final REFER response
- **THEN** the subscriber SHALL deliver the notification and respond through the event usage.

### Requirement: Refer subscription duration

An accepting notifier SHALL select the refer subscription duration and signal remaining seconds in Subscription-State on active or pending NOTIFY. An initial REFER transaction SHALL NOT negotiate that duration or emit an automatic duration in its response. A request MAY carry Expires, but its value SHALL NOT set the subscription duration (RFC 3515 §§2.2, 2.4.4, 3.4).

#### Scenario: Receive a legacy duration on REFER

- **GIVEN** a notifier that selects 90 seconds for a refer subscription
- **WHEN** the notifier accepts a REFER containing Expires 600 and immediately reports an active state
- **THEN** the accepted duration SHALL derive from the notifier's selection
- **AND** the NOTIFY SHALL convey the applicable remaining time in Subscription-State.

### Requirement: Refer notification identity

Each refer NOTIFY SHALL identify the corresponding subscription dialog and carry Event `refer` and Subscription-State. For the first REFER in a dialog the Event id MAY be absent or equal the REFER CSeq number. For later REFERs sharing the same dialog, the notifier SHALL include the corresponding REFER CSeq number as the Event id (RFC 3515 §§2.4.4, 2.4.6).

#### Scenario: Match the first REFER with either supported form

- **GIVEN** the first REFER on a dialog has CSeq 41
- **WHEN** a valid matching NOTIFY is processed with Event `refer` or `refer;id=41`
- **THEN** the NOTIFY SHALL correlate with that REFER usage.

#### Scenario: Correlate distinct transfer attempts on one dialog

- **GIVEN** a second successful REFER uses CSeq 49 on a dialog that already carried a REFER
- **WHEN** the notifier reports on the second action
- **THEN** its Event SHALL be `refer;id=49`
- **AND** the subscriber SHALL apply the report to the second usage.

### Requirement: Independent forked refer subscriptions

When an out-of-dialog REFER forks and more than one branch establishes a refer subscription, the subscriber SHALL associate each subscription with its own dialog identity and keep its progress and termination independent (RFC 3515 §3.9).

#### Scenario: Receive results from two accepting branches

- **GIVEN** two branches of one REFER establish subscriptions with distinct remote tags
- **WHEN** a terminal success arrives on one branch while the other still reports progress
- **THEN** the subscriber SHALL record success and termination for the first branch while the second remains active
- **AND** a later terminal failure on the second branch SHALL remain separately observable.

### Requirement: Refer status fragment

Every refer NOTIFY SHALL carry a complete status snapshot in `message/sipfrag` beginning with a SIP response status line. The recipient SHALL accept a valid status-line-only body and a valid fragment with additional permitted fields. The omitted MIME version SHALL mean 2.0 under RFC 3420 §§2, 5 (RFC 3515 §2.4.5).

#### Scenario: Receive a minimal transfer status

- **WHEN** a matching refer NOTIFY carries `message/sipfrag` without a version and a body of `SIP/2.0 100 Trying` followed by CRLF
- **THEN** the body SHALL be accepted as a SIP/2.0 status fragment.

### Requirement: Refer status construction

The notifier SHALL let the application prepare and separately send a status report for an ordinary provisional or final SIP code. It SHALL format the status line with the supplied reason phrase or the standard phrase and a terminating CRLF (RFC 3515 §2.4.5, RFC 3420 §2).

#### Scenario: Prepare a final status with an explicit reason

- **WHEN** the notifier prepares a report with status 486 and reason `Target Busy`
- **THEN** the status line SHALL be `SIP/2.0 486 Target Busy` followed by CRLF.

### Requirement: Refer notification delivery and disposition

The refer receive operation SHALL expose the notification media type and raw SIP fragment to the application. The embedded status describes progress with 1xx, success with 2xx, or unsuccessful outcome with a final failure status. The response to NOTIFY SHALL use the event subscription response contract independently of the embedded status (RFC 3515 §2.4.5).

#### Scenario: Acknowledge a report of transfer failure

- **WHEN** the subscriber successfully processes a matching NOTIFY reporting an embedded 486
- **THEN** its callback SHALL receive the original media type and body carrying 486
- **AND** it SHALL be able to acknowledge NOTIFY with 200 independently.

### Requirement: Refer current status report

The notifier SHALL be able to prepare a current status notification using the previously reported fragment while the subscription is active.

#### Scenario: Repeat an active status

- **GIVEN** an active usage that previously reported `SIP/2.0 100 Trying`
- **WHEN** the application asks to prepare its current report
- **THEN** the NOTIFY SHALL repeat the last reported fragment and convey the active state.

### Requirement: Normal refer report termination

The notifier SHALL report normal completion with Subscription-State `terminated;reason=noresource`, for both successful and unsuccessful actions. It MAY send the final report as its first NOTIFY (RFC 3515 §§2.4.4–2.4.7).

#### Scenario: Finish before a provisional report is needed

- **WHEN** the action completes unsuccessfully before the first NOTIFY is prepared
- **THEN** the first NOTIFY MAY carry the final failure status
- **AND** that report SHALL carry `terminated;reason=noresource`.

### Requirement: Intermediate refer notification frequency

The default report policy SHALL allow coalescing or omitting intermediate progress. The notifier SHOULD normally send refer notifications at most once per second while preserving its obligations to report immediately on acceptance and to report the final result (RFC 3515 §§2.4.4, 2.4.7, 3.10).

#### Scenario: Receive frequent provisional progress

- **GIVEN** a pending referred action generates several provisional responses in one second
- **WHEN** the default notifier reports intermediate progress
- **THEN** its normal rate policy SHALL permit coalescing or omitting those intermediate updates.

### Requirement: Refer refresh and unsubscribe

A subscriber SHALL be able to refresh or terminate an existing refer report subscription using SUBSCRIBE with the corresponding REFER CSeq as its Event id. Zero expiry SHALL request termination of the subscription and SHALL NOT cancel the referenced action (RFC 3515 §§2.4.4, 2.4.6).

#### Scenario: End reports while the action is pending

- **GIVEN** an existing refer subscription for a REFER with CSeq 49
- **WHEN** the subscriber requests zero expiry
- **THEN** it SHALL use SUBSCRIBE with `Event: refer;id=49` and `Expires: 0`
- **AND** the unsubscription SHALL leave the referenced action independent.

### Requirement: Optional refer subscription profiles

Carrying Refer-Sub as a generic field SHALL preserve the implicit transfer helper's behavior. Where an application separately enables RFC 4488 suppression, it MUST use a non-forking target and obtain a 2xx echoing `Refer-Sub: false`. RFC 7614 explicit and no-subscription operation and RFC 3892 identity are optional outside this profile.

#### Scenario: Carry a proposal without enabling suppression

- **WHEN** the application inserts a generic `Refer-Sub: false` on a REFER issued with the implicit helper
- **THEN** the field SHALL be available to serialize
- **AND** field carriage alone SHALL NOT suppress the implicit subscription.

#### Scenario: Request suppression through an application profile

- **GIVEN** separately enabled RFC 4488 negotiation with a non-forking target
- **WHEN** the 2xx response omits Refer-Sub or returns true
- **THEN** the request SHALL remain subject to the implicit subscription.

### Requirement: Replaces capability

An endpoint with the Replaces extension enabled SHALL advertise the `replaces` option in its Supported capabilities (RFC 3891 §6.2).

#### Scenario: Enable dialog replacement

- **WHEN** the endpoint enables the Replaces extension
- **THEN** its Supported capabilities SHALL include `replaces`.

### Requirement: Replaces header representation

A valid replacement INVITE SHALL carry one Replaces field containing the target Call-ID and exactly one `to-tag` and one `from-tag`. Header operations SHALL expose those values, the optional `early-only` flag and extension parameters, and preserve identifier spelling (RFC 3891 §6.1).

#### Scenario: Round trip a supplied replacement field

- **GIVEN** a header specifying Call-ID `Call-a`, `from-tag=Far`, `to-tag=Near`, `early-only` and an extension parameter
- **WHEN** the header is parsed and rendered into an INVITE
- **THEN** the identifier spellings, flag and extension parameter SHALL survive the round trip.

### Requirement: Invalid Replaces request combinations

The responding UA SHALL return 400 for multiple Replaces fields, Replaces on a request other than INVITE, or Replaces accompanied by a header with contradictory call-control semantics (RFC 3891 §3).

#### Scenario: Reject a disallowed Replaces request

- **WHEN** the UA receives any of these combinations in an otherwise valid request
- **THEN** it SHALL reject the request with 400.

### Requirement: Verification without Replaces

Verification of an initial INVITE without Replaces SHALL succeed without selecting an existing dialog.

#### Scenario: Verify an ordinary new invitation

- **WHEN** the application verifies an initial INVITE with no Replaces field
- **THEN** the operation SHALL return success with no matched dialog.

### Requirement: Replaces dialog identity match

The replacement check SHALL match Call-ID case-sensitively and interpret `to-tag` as the recipient's local tag and `from-tag` as its remote tag. Tag tokens SHALL compare without regard to ASCII case (RFC 3891 §§3, 6.1 and RFC 3261 §§7.3.1, 25.1).

#### Scenario: Match the correct tag orientation

- **GIVEN** a confirmed dialog with Call-ID `Call-a`, local tag `Near` and remote tag `Far`
- **WHEN** Replaces names `Call-a;to-tag=near;from-tag=far`
- **THEN** the checker SHALL identify that dialog
- **AND** a case-only change to Call-ID or swapping the tags SHALL cause that identity to be unmatched.

### Requirement: Replaces missing or ineligible identity

A missing or ambiguous dialog match or a match to a dialog established by a method other than INVITE SHALL reject replacement with 481. A missing match includes an original dialog whose identity is no longer available (RFC 3891 §3).

#### Scenario: No uniquely available matching INVITE dialog

- **WHEN** a well-formed replacement request targets an unknown identity, one matching multiple dialogs, or a dialog created solely by SUBSCRIBE
- **THEN** the UA SHALL reject it with 481.

### Requirement: Replaces confirmed dialog eligibility

A confirmed matching INVITE dialog SHALL be eligible for verification without `early-only`. The responder SHALL reject the replacement with 486 when `early-only` is present (RFC 3891 §3).

#### Scenario: The dialog became confirmed before replacement

- **WHEN** Replaces contains `early-only` and the matching INVITE dialog is confirmed
- **THEN** the replacement SHALL be rejected with 486.

### Requirement: Replaces early dialog eligibility

A matching early INVITE dialog initiated by the local UA SHALL be eligible for verification whether or not `early-only` is present. A matching early dialog initiated by the remote UA SHALL produce 481 regardless of that flag (RFC 3891 §§3–4).

#### Scenario: Compare two early dialogs

- **WHEN** the checker receives a well-formed Replaces field for a locally originated early dialog
- **THEN** it SHALL identify the eligible dialog
- **AND** the equivalent verification for a remotely originated early dialog SHALL reject with 481.

### Requirement: Outgoing early dialog replacement restriction

A UA selecting an outgoing replacement for a known early dialog SHALL send the replacement INVITE only if the target of that INVITE originated the early dialog (RFC 3891 §4).

#### Scenario: The target received the original early invitation

- **GIVEN** the application selects a known early dialog that the proposed target did not originate
- **WHEN** the UA decides whether to send the replacement INVITE
- **THEN** it SHALL withhold the replacement INVITE.

### Requirement: Replaces known terminated dialog

When a uniquely matched INVITE dialog is still identifiable as terminated, its replacement SHALL be declined, normally with 603 as recommended by RFC 3891 §3.

#### Scenario: Replace an identifiable terminated invitation

- **GIVEN** that the earlier INVITE dialog is identifiable and terminated
- **WHEN** the responding UA evaluates a new INVITE that names it in Replaces
- **THEN** it SHALL decline the replacement and SHOULD use 603.

### Requirement: Replaces verification result and guarded access

The verifier SHALL expose an eligible dialog or a failure outcome suitable for the application to use in a rejection response. On a successful match with guarded access requested, the dialog SHALL remain guarded until the caller releases it. Verification SHALL perform no authorization, response submission or dialog termination.

#### Scenario: Return a guarded match for application review

- **WHEN** an application requests guarded verification of Replaces against an eligible dialog
- **THEN** it SHALL receive the guarded dialog and be able to release its access
- **AND** the verifier SHALL send no response or dialog termination message.

#### Scenario: Return a failure for application disposition

- **WHEN** the verifier detects an unmatched identity
- **THEN** it SHALL expose failure with response status 481 for application disposition.

### Requirement: Application-authorized dialog replacement

The accepting UA SHALL authorize a matched active dialog replacement before accepting a new INVITE. If acceptance fails it SHALL return an appropriate failure and preserve the original. For an accepted replacement it SHALL send 2xx on the new INVITE before using BYE on a confirmed original or CANCEL on a locally initiated early original (RFC 3891 §3).

#### Scenario: Complete a confirmed dialog replacement

- **GIVEN** the application has authorized the replacement and can accept the new INVITE
- **WHEN** it performs the replacement of a confirmed dialog
- **THEN** it SHALL send 2xx to the new INVITE before sending BYE on the original.

#### Scenario: Reject without changing the existing call

- **WHEN** policy disallows an otherwise eligible replacement
- **THEN** the UA SHALL send an appropriate rejection and preserve the original dialog.

### Requirement: Attended transfer URI header mapping

When an application-approved SIP URI containing a valid Replaces value is supplied as the remote identity and default target of an initial INVITE session, or as the target of an independent INVITE builder, the supplied Replaces URI header and optional `Require: replaces` SHALL become decoded SIP header fields. The Request-URI SHALL exclude the URI header components (RFC 3261 §19.1.5, RFC 5589 §§7.3, 7.5).

#### Scenario: Use an approved Refer-To URI for the replacement invitation

- **GIVEN** an approved target SIP URI carrying an escaped Replaces value and a separate Require value of `replaces`
- **WHEN** the application prepares an initial replacement INVITE through either supported preparation path
- **THEN** the Request-URI SHALL identify the target without the header query
- **AND** the message SHALL contain the decoded Replaces identity and `Require: replaces`.

### Requirement: Eligibility to send a URI-derived replacement request

Before transmitting a replacement request formed from an attended transfer URI, the sending UA SHALL verify that the resulting SIP request is valid and any extension that the resulting request requires is supported locally (RFC 3261 §19.1.5).

#### Scenario: Withhold an ineligible derived INVITE

- **WHEN** a replacement INVITE formed from a selected URI would be invalid or require an extension unsupported by the sending UA
- **THEN** the sending UA SHALL withhold transmission.

### Requirement: Implicit refer SUBSCRIBE admission

An accepted REFER SHALL originate the subscription in the implicit-only profile. An otherwise valid refer SUBSCRIBE without a matching live usage SHALL receive 403 and SHALL create no usage or confirmation NOTIFY. Refresh and termination SHALL identify the usage by its REFER CSeq as Event ID, even when the first NOTIFY omitted that ID. A separately enabled explicit subscription profile follows RFC 7614 §7 (RFC 3515 §§2.4.4, 2.4.6).

#### Scenario: Refuse creation by SUBSCRIBE

- **GIVEN** the refer package is registered in the implicit-only profile
- **WHEN** an otherwise valid out-of-dialog SUBSCRIBE names refer with no corresponding usage
- **THEN** it SHALL receive 403 with no usage creation or confirmation NOTIFY.

#### Scenario: Refuse a different REFER sequence identity

- **GIVEN** a live refer usage originated from REFER CSeq 49 on the same dialog
- **WHEN** an otherwise valid SUBSCRIBE carries `Event: refer;id=50` and no such usage exists
- **THEN** it SHALL receive 403 without changing the existing usage or sending confirmation NOTIFY.

#### Scenario: Refresh a usage whose initial NOTIFY omitted the event ID

- **GIVEN** a live refer usage originated from REFER CSeq 49 and the first NOTIFY had no event ID
- **WHEN** an otherwise acceptable in-dialog refresh carries `Event: refer;id=49`
- **THEN** the request SHALL refresh that usage without creating another one.
