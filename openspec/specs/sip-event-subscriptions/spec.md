# sip-event-subscriptions Specification

## Purpose
Define the SIP event package registry, lexical subscription fields and initial subscriber and notifier admission contracts.

## Requirements

### Requirement: Register independent endpoint event packages

The service SHALL accept an event name, default expiry, media types and indication of notifier support. It SHALL retain its own values. The same token compared with ASCII case folding SHALL be rejected as a duplicate without changing the existing registration.

#### Scenario: Preserve the original registration across caller changes

- **WHEN** an application registers two event tokens with distinct defaults and media and attempts to register a case variant
- **THEN** the service SHALL retain each original token, interval and media list independently

### Requirement: Advertise applicable event package capabilities

The service SHALL expose its registered list. An applicable generated Allow-Events field SHALL include the registered notifier names. A prepared SUBSCRIBE SHALL advertise the selected package's media and the endpoint Accept capability SHALL include registered media types.

#### Scenario: Advertise only notifier packages

- **WHEN** notifier packages and a subscriber-only package are registered
- **THEN** Allow-Events SHALL contain the notifier package names
- **AND** a prepared SUBSCRIBE SHALL contain just the applicable package's Accept types

### Requirement: Carry typed lexical event fields

The SIP codec SHALL expose typed Event, Allow-Events and Subscription-State. Event SHALL support compact o, retain token spelling, preserve optional ID and extension parameters, and produce independent copies. Subscription-State SHALL preserve state, reason, extensions and explicit zero expiry or retry delay distinctly from omission.

#### Scenario: Copy compact Event and explicit zero state

- **WHEN** a caller parses a compact Event and Subscription-State with named zero delays plus optional extensions
- **THEN** owned copies and encoded fields SHALL retain the identifiers, extensions and presence information

### Requirement: Admit initial SUBSCRIBE under application control

The service SHALL allow the application to inspect and handle initial SUBSCRIBE before creating a notifier usage. An unhandled missing or unsupported Event SHOULD receive 489 through an ordinary server transaction and SHALL establish no usage or confirmation NOTIFY. Malformed or repeated Event in default processing SHALL receive 400.

#### Scenario: Refuse an unsupported event

- **WHEN** an unhandled initial request names an unsupported event
- **THEN** the peer SHALL receive the transaction refusal without an associated notifier usage

### Requirement: Prepare a subscriber and its counted expiry

A subscriber created for a registered event SHALL start in Null with the registered default. Lookup SHALL preserve the requested Event spelling and an omitted ID SHALL produce an opaque, distinct default. Request preparation SHALL include one Event, Expires, applicable advertisements and allowed application headers. Omission SHALL use the stored interval. An explicit accepted preparation SHALL store the supplied interval including zero.

#### Scenario: Prepare explicit zero and then omit expiry

- **WHEN** an application prepares a request with interval zero and prepares another with omitted interval
- **THEN** each request SHALL carry zero and the same Event identity
- **AND** the usage SHALL remain Null until transmission starts

### Requirement: Send initial SUBSCRIBE through a native transaction

Successful submission SHALL transfer one request reference and associate the native transaction with the subscriber. An initial transaction SHALL enter SENT, preserve it across provisionals and advance it to ACCEPTED on success unless NOTIFY already supplied state. Unhandled initial failure SHALL end the attempt. A handled authentication challenge SHALL preserve the subscription identity and use fresh transaction sequence and branch values.

#### Scenario: Continue an initial challenge

- **WHEN** a retained initial SUBSCRIBE receives a handled Digest challenge while SENT
- **THEN** the callback SHALL receive the challenge and the authorized request SHALL have the same Call-ID, dialog tags, Event identity and expiry with fresh CSeq and Via branch
- **AND** the independently retained original SHALL remain available until released

#### Scenario: Accept a notification before a legacy final

- **WHEN** a matching early NOTIFY is accepted followed by a final 202 to SUBSCRIBE
- **THEN** the later response SHALL leave the notification-established state intact

### Requirement: Accept legacy subscription success responses

Peer 202 SHALL have 200 semantics. The service SHALL prohibit generation of 202 for SUBSCRIBE or NOTIFY.

#### Scenario: Do not originate legacy success

- **WHEN** a caller selects 202 for SUBSCRIBE or NOTIFY
- **THEN** the service SHALL prevent its transmission

### Requirement: Match NOTIFY by exact subscription identity

The service SHALL match complete existing dialog tags, the Event package token and Event ID including its presence and spelling, and SHALL ignore unrelated event parameters. During the original admission window an out-of-dialog SUBSCRIBE SHALL match notifications by its Call-ID and local tag and may admit independent remote tags under package policy. Explicit no-ID opt-in SHALL allow each eligible branch to adopt the peer's ID.

#### Scenario: Correlate a new remote tag and an adopted ID

- **WHEN** an eligible package receives an early valid NOTIFY with a new remote tag and an Event ID after explicitly omitting its ID
- **THEN** the accepted branch SHALL retain that remote tag and match its adopted ID exactly thereafter

### Requirement: Establish and refresh the subscriber target

The first accepted nonterminal NOTIFY SHALL supply the remote tag, Contact and Record-Route in incoming order, including an empty route set. SUBSCRIBE responses SHALL neither establish a usage nor set an initial route set. Existing dialog usages SHALL preserve their routes. Successful SUBSCRIBE and NOTIFY SHALL refresh only their own dialog targets as applicable. A new subscription addressed to an existing remote GRUU SHALL use a new dialog.

#### Scenario: Establish the branch from NOTIFY despite a conflicting response

- **WHEN** the successful initial SUBSCRIBE response has one Record-Route set and a matching accepted NOTIFY supplies another
- **THEN** an in-dialog refresh SHALL use the NOTIFY's Contact and route set

### Requirement: Select and apply a native NOTIFY final

A structurally valid matching NOTIFY SHALL reach its optional callback with its request, exact dialog, server transaction and prior state. The callback MAY select a final status, reason, headers and an acceptable body. The service SHALL default to 200 promptly. It SHALL apply the reported state after submitting a successful final and SHALL preserve it after a non-2xx final.

#### Scenario: Reject a terminal notification

- **WHEN** an active usage replies to a matched terminal NOTIFY with a selected non-2xx
- **THEN** the usage SHALL remain active and await a replacement notification

### Requirement: Maintain independent subscriber lifetimes

A successful positive SUBSCRIBE SHALL apply a bounded grant only to its matching branch, preserve the interval when Expires is omitted and respect an earlier effective NOTIFY deadline for the same exchange. Active and pending notification expiry SHALL only shorten an existing deadline.

#### Scenario: Preserve the interval and a shorter deadline

- **WHEN** a NOTIFY signals a shorter lifetime around the response to a positive SUBSCRIBE
- **THEN** the confirmed branch SHALL renew using the response's interval before the earlier deadline

### Requirement: Keep original branch admission and confirmation deadlines

Each sent SUBSCRIBE SHALL start Timer N at 64 times SIP T1. The first valid matching NOTIFY SHALL satisfy confirmation. A timeout without confirmation SHALL end the attempt or refreshed usage. The original, unchanged deadline SHALL govern new branch admission independently of confirmation, including when a terminating initial notification precedes another fork. Refresh SHALL open no new branch window. A final rejection preserving a grant SHALL discharge the rejected attempt's confirmation wait.

#### Scenario: Admit eligible forks until the original cutoff

- **WHEN** a multi-branch subscription confirms one tag and receives other new tags before and after the original Timer N deadline
- **THEN** the otherwise valid early tag SHALL be admitted and the late tag SHOULD receive 481
- **AND** existing usages SHALL continue independently

### Requirement: End a subscriber after fetch, unsubscription or rejected notification

An initial expiry-zero SUBSCRIBE SHALL support a one-time fetch with the terminal NOTIFY before or after 200. An in-dialog expiry-zero SUBSCRIBE SHALL leave the usage awaiting a terminal notification and after success SHALL start a configurable default five-second local wait. The first applicable timeout SHALL end it once with reason timeout.

#### Scenario: Receive terminal notification before unsubscribe success

- **WHEN** a subscriber accepts the terminal NOTIFY before the expiry-zero response
- **THEN** the usage SHALL terminate and the later success SHALL open no new wait

### Requirement: Keep subscription CANCEL and other dialog users independent

A matching CANCEL for SUBSCRIBE or NOTIFY SHALL receive its ordinary transaction response while the original operation continues. The subscriber SHALL use expiry-zero SUBSCRIBE for unsubscription. Ending or releasing a usage SHALL preserve other users of its native dialog. A late notification for its ended identity SHALL use ordinary unmatched processing.

#### Scenario: Cancel a live NOTIFY transaction

- **WHEN** a matching CANCEL arrives while a known NOTIFY is being answered
- **THEN** the CANCEL SHALL receive its own final and the NOTIFY SHALL retain its independent transaction outcome

### Requirement: Reject invalid or unmatched notifications

A malformed or absent Event SHALL receive 400, an unsupported package SHALL receive 489, and a known package with no matching usage SHALL receive 481. A matched request without one valid Subscription-State SHALL receive 400.

#### Scenario: Discard invalid state before calling the application

- **WHEN** a NOTIFY matches an existing usage and omits Subscription-State
- **THEN** its native server transaction SHALL send 400 without invoking the receive callback

### Requirement: Report accepted remote subscription state

The service SHALL preserve an unknown state token and expose a terminal reason. Terminal expiry SHALL have no scheduling effect and retry information SHALL remain available in the request.

#### Scenario: Apply a remote terminal reason

- **WHEN** the subscriber accepts a terminal NOTIFY with a reason, expiry and retry delay
- **THEN** the resulting state SHALL preserve the reason, have no renewal deadline and expose the retry delay in the request

### Requirement: Renew the subscription before expiry

Renewal SHALL run before expiry with a configurable default five-second lead. The service SHALL invoke a configured renewal callback or submit the branch's stored interval. Terminating refresh responses SHALL end the branch according to RFC 6665 §4.1.2.2. Other final rejections SHALL keep the previous grant and deadline.

#### Scenario: Reject a proposed renewal without losing the previous grant

- **WHEN** a refresh proposes a new interval and receives a nonterminating rejection
- **THEN** subsequent refresh preparation SHALL continue to use the previous grant

### Requirement: Unsubscribe after a rejected notification

After rejecting a matched NOTIFY the service SHALL wait for a new valid matching notification for a configurable default five-second duration and submit an expiry-zero request if it can still unsubscribe.

#### Scenario: No replacement arrives

- **WHEN** the replacement wait expires while the established subscription can unsubscribe
- **THEN** the service SHALL submit SUBSCRIBE with Expires zero

### Requirement: Allocate a bounded notifier grant

Applications SHALL be able to allocate a notifier in NULL on a supplied server dialog for a validated initial SUBSCRIBE. Its default interval SHALL be the package default bounded by the request, including explicit zero. An unacceptable positive refresh SHOULD receive 423. An initial 423 SHALL require a positive request below 3600 seconds and below the configured minimum. A 423 SHALL include Min-Expires.

#### Scenario: Select a grant and reject a short interval

- **WHEN** an application examines SUBSCRIBE with absent, oversized, zero and too-short positive expiry values
- **THEN** the service SHALL distinguish the default, clamped grant, zero fetch and applicable 423 with its minimum

### Requirement: Control notifier acceptance and confirmation

An accepted initial SUBSCRIBE SHALL promptly receive 200 with the granted Expires and permitted application metadata. Acceptance alone SHALL preserve the notifier's notification state. Application code SHALL be able to supply a separate prompt confirmation and send NOTIFY before or after 200.

#### Scenario: Accept with pending authorization

- **WHEN** the application selects 200 and provides a separate pending NOTIFY while authorization is unresolved
- **THEN** the peer SHALL be able to receive either result first and observe both independent messages

### Requirement: Generate notifier requests with package content

Preparation SHALL produce an owned editable NOTIFY with one usage Event and one Subscription-State. Pending and active NOTIFY SHALL carry whole seconds of remaining grant, including zero. A terminal NOTIFY SHALL omit expiry and include a supplied reason. The package SHALL control the body format within the corresponding SUBSCRIBE Accept, or its default when absent. Responses SHALL omit Event and Subscription-State.

#### Scenario: Prepare a terminal draft without changing state

- **WHEN** the application prepares a reasoned terminal NOTIFY while the usage is pending
- **THEN** the draft SHALL contain the exact event and terminal reason without expiry
- **AND** the usage SHALL stay pending before submission

### Requirement: Apply notifier state when a request is sent

Successful local submission SHALL apply the prepared state before the peer final. Local failure before transmission SHALL preserve the previous state. The independent native transaction SHALL report its outcome with the notifier, including after a terminal NOTIFY has ended the usage.

#### Scenario: Observe final delivery after local termination

- **WHEN** an application submits a terminal NOTIFY and the peer responds later
- **THEN** the usage SHALL already be terminated when the transaction reports the peer response

### Requirement: Commit and confirm a notifier refresh

A matching positive refresh SHALL invoke its callback with the proposed grant and request. The application MAY supply final status, reason, allowed headers and a response body. Successful response SHALL commit the grant bounded by the request. A confirmation staged during the callback SHALL follow the written response. A rejected positive refresh SHALL preserve the previous grant and discard its staged confirmation.

#### Scenario: Stage a confirmation with a new expiry

- **WHEN** the callback chooses a positive grant and submits a confirmation draft
- **THEN** the peer SHALL receive the successful SUBSCRIBE response before the NOTIFY
- **AND** the NOTIFY expiry SHALL reflect the committed grant

### Requirement: Answer unsubscribe and initial fetch

An in-dialog zero request SHALL invoke the refresh callback with local timeout termination. A successful response with zero expiry SHALL override the callback's chosen status and preserve allowed metadata. The framework SHALL send the caller's terminal NOTIFY after the successful response. Acceptance of an initial zero-duration fetch SHALL send 200 with zero and invoke the timeout policy.

#### Scenario: Unsubscribe despite the callback's status selection

- **WHEN** the callback returns an error status and stages a terminal timeout NOTIFY for a matching zero refresh
- **THEN** its SUBSCRIBE response SHALL be 200 with zero and SHALL precede the terminal NOTIFY

### Requirement: Control notifier timeout and failure removal

Natural expiry or a successful initial fetch SHALL offer the installed timeout callback control of the terminal timeout NOTIFY. The service SHALL send that notification when no callback is installed. A recovery timer SHALL allow a relative delay or cancellation with zero. Mandatory final NOTIFY errors SHALL retire the usage without a follow-up notification. Local Timer F expiry SHOULD retire the usage, with a transaction outcome distinguishable from a peer final.

#### Scenario: Observe mandatory removal without an extra NOTIFY

- **WHEN** a nonterminal NOTIFY receives final 481
- **THEN** the notifier SHALL retire and the outcome SHALL identify the received response
- **AND** retirement SHALL send no further NOTIFY

### Requirement: Preserve scoped usage context and dialog survival

Local exceptional termination SHALL send no SIP request and SHALL report state only when requested. A retained notifier SHALL expose state and its own module context beyond native usage retirement. Ending it SHALL preserve other users of the dialog and its sequence and routes. A conforming notifier SHALL use a supplied local GRUU. A notifier MAY decline a new usage on a legacy dialog with 403.

#### Scenario: Inspect and keep using a shared dialog

- **WHEN** a retained notifier on a shared dialog ends
- **THEN** the application SHALL be able to inspect its own saved state and module data, and surviving users SHALL retain their dialog identity and routes

### Requirement: Sequence typed package acceptance with the NOTIFY outcome

The subscriber SHALL allow an owned immutable package snapshot to be committed with the successful final response write for a current NOTIFY. Publication SHALL precede the resulting state callback and SHALL be absent on failed responses or discarded work. Configured usage headers SHALL follow prepared and automatic SUBSCRIBE. An opt-in request preference SHALL remain independent of shorter grants.

#### Scenario: Publish package state before the resulting state callback

- **WHEN** a matched NOTIFY is accepted and a package supplied a snapshot
- **THEN** a resulting state callback SHALL observe the committed package state

### Requirement: Bind package NOTIFY content to accepted media and application policy

A notifier SHALL support an optional package media selector and content builder outside its state lock. An accepted SUBSCRIBE SHALL publish its selected representation at the native successful write boundary. A declined positive media offer SHALL preserve the previous accepted representation. A configured refresh callback MAY take ownership of its confirmation. Automatic confirmation and timeout SHALL use the native event lanes.

#### Scenario: Construct configured content for an accepted refresh

- **WHEN** the successful refresh response is written and the package uses automatic confirmation
- **THEN** its content builder SHALL receive the accepted representation
- **AND** the resulting draft SHALL be delivered through the existing notification sequence

### Requirement: Terminate a subscriber usage locally

Explicit subscriber termination SHALL end live branches without sending a SIP request, cancel pending work and leave terminal state available for inspection. It SHALL report state only when requested. An already claimed callback MAY finish, and requested terminal state callbacks SHALL follow the native serialized state delivery.

#### Scenario: Explicitly end multiple branches

- **WHEN** an application locally terminates a subscriber with two live branches and requests state reporting
- **THEN** each branch SHALL report TERMINATED once and no SIP request SHALL be sent

#### Scenario: End a usage silently

- **WHEN** an application requests local termination without reporting
- **THEN** the subscriber SHALL expose its terminal state and no local termination callback SHALL run

### Requirement: Delegate opted-in unsolicited NOTIFY to the endpoint

A registered package SHALL be able to let an unsolicited out-of-dialog NOTIFY continue to endpoint modules. This SHALL create no package usage, invoke no subscription callback and send no package response. Existing in-dialog association and refusal rules SHALL remain in effect.

#### Scenario: Receive message-summary outside a dialog

- **WHEN** an opted-in event receives an unsolicited NOTIFY with no To tag and no associated transaction
- **THEN** endpoint handlers SHALL have the opportunity to handle the request

### Requirement: Allow application media in prepared notifier drafts

An application-owned draft MAY carry content before its media is admitted. Submission and final wire validation SHALL enforce the applicable accepted SUBSCRIBE offer even if the draft body was edited. Packages selecting a required representation for admission SHALL be able to admit other explicitly offered application media on submission.

#### Scenario: Prepare then attempt to send an unsupported type

- **WHEN** the application prepares a text/plain body for a subscriber that accepted only application/simple-message-summary
- **THEN** the draft SHALL expose the text/plain body and submission SHALL reject it without sending

#### Scenario: Confirm removal without inherited incompatible content

- **WHEN** an accepted zero-expiry request excludes the remembered body media and an automatic or application-owned terminal NOTIFY would otherwise inherit it
- **THEN** its terminal confirmation SHALL be bodyless

#### Scenario: Confirm removal with an eligible alternative

- **WHEN** an accepted zero-expiry request offers the application's alternate type and omits the package's usual representation
- **THEN** an eligible alternate body SHALL remain available for the terminal confirmation

### Requirement: Seed an implicit refer usage from REFER

The event framework SHALL support an implicit refer usage starting with REFER, with native attempt admission, callback ownership and branch timers. The usage SHALL accept a matching early NOTIFY. It SHALL retain the REFER CSeq for SUBSCRIBE independently of optional omission on the first usage's NOTIFY. A REFER response SHALL report transaction acceptance without applying an Expires grant.

#### Scenario: Preserve the report and subscription identifiers

- **WHEN** a first matching refer NOTIFY omits its ID before the REFER response
- **THEN** the usage SHALL be able to accept it and a subsequent SUBSCRIBE SHALL include the REFER CSeq

#### Scenario: Apply a negotiated SUBSCRIBE refresh grant

- **WHEN** a refer usage receives a successful refresh SUBSCRIBE response and its matching NOTIFY in either order
- **THEN** the SUBSCRIBE grant SHALL set the renewal interval and the NOTIFY MAY shorten its effective deadline

### Requirement: Refuse implicit refer subscriptions without an existing usage

An implicit-only refer package SHALL decline an otherwise valid SUBSCRIBE that matches no live refer subscription with 403. It SHALL create no new notifier or confirmation in this case.

#### Scenario: Refuse a different refer Event ID

- **WHEN** a SUBSCRIBE names refer with an ID that identifies no live usage on the dialog
- **THEN** the event framework SHALL respond 403 without changing any other usage
