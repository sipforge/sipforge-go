# sip-event-subscriptions Specification

## Purpose

Define the generic SIP SUBSCRIBE and NOTIFY usage, its event package interface, and its lifetime within a SIP dialog.

## Requirements

### Requirement: Endpoint event package registration

After the subscription framework is initialized on an endpoint, a package module SHALL be able to register an event token, default interval in seconds and accepted media types. The framework SHALL retain the registered values independently of the caller's input storage.

#### Scenario: Register separate events for one module
- **WHEN** a module registers two distinct event tokens with different defaults and media types and then changes the input buffers
- **THEN** each registration SHALL retain its own original token, interval and media types.

### Requirement: Duplicate event registration

The registry SHALL reject duplicate event names using ASCII case-insensitive comparison and preserve the original registration.

#### Scenario: Register a case variant from another module
- **GIVEN** a module registered `example` with a 90-second default
- **WHEN** another module attempts to register `Example` with a different default
- **THEN** registration SHALL report a duplicate and retain `example` and the 90-second default.

### Requirement: Registered package advertisement

The framework SHALL expose its registered-package list. Generated Allow-Events SHALL list the packages the endpoint serves as a notifier. Generated SUBSCRIBE Accept SHALL use the selected package's media types. Endpoint Accept SHALL include the configured media types from its registered packages (RFC 6665 §4.4.4).

#### Scenario: Advertise two registered packages
- **GIVEN** an initialized framework has no registered packages
- **WHEN** two packages with distinct media types are registered for notifier use and a SUBSCRIBE is prepared for the first
- **THEN** the framework's formerly empty Allow-Events list and the request's Allow-Events SHALL contain both tokens
- **AND** the request's Accept SHALL contain the first package's media types
- **AND** the endpoint Accept capability SHALL include both packages' types.

### Requirement: Event header data

The event framework SHALL expose typed Event, Subscription-State and constructed Allow-Events fields. Event SHALL retain the event token spelling, optional ID and extension parameters. Subscription-State SHALL expose its state token, reason, expiry, retry delay and extensions, preserving omission separately from zero. These contracts use RFC 6665 §§8.2 and 8.4 with the common SIP header rules.

#### Scenario: Parse and copy event fields
- **WHEN** a caller parses a compact `o` field with an ID and both bare and valued extensions and copies it
- **THEN** the copy and its serialization SHALL preserve the token spelling, ID and both extensions.

#### Scenario: Inspect explicit zero and omission
- **WHEN** the caller parses and copies Subscription-State with `expires=0`, mixed-case `Retry-After=0` and an extension, and separately parses a header omitting those named parameters
- **THEN** the copy SHALL retain both zeros and the extension
- **AND** the second header SHALL expose both parameters as omitted.

### Requirement: Event request header presence

Generated SUBSCRIBE and NOTIFY SHALL each carry exactly one Event header. Generated NOTIFY SHALL carry exactly one Subscription-State. Other generated messages in this usage SHALL omit Subscription-State, and generated responses SHALL omit Event (RFC 6665 §§3.1.2, 3.2.1, 8.2 and 8.4).

#### Scenario: Generate a complete subscription exchange
- **WHEN** the endpoints generate SUBSCRIBE, NOTIFY and their successful responses
- **THEN** each request SHALL carry one Event and only NOTIFY SHALL carry Subscription-State
- **AND** neither response SHALL carry Event or Subscription-State.

### Requirement: Initial SUBSCRIBE admission

An endpoint application SHALL be able to receive an initial SUBSCRIBE and select admission before creating a notifier usage. An unsupported package or a missing Event in ordinary RFC 6665 processing SHOULD receive 489. An initial refusal SHALL establish no usage and generate no confirmation NOTIFY.

#### Scenario: Reject an unsupported event through the application
- **WHEN** an initial SUBSCRIBE names an unsupported event and the dispatcher selects refusal
- **THEN** the application SHALL be able to send 489 through the incoming SIP transaction without creating a notifier usage or sending NOTIFY.

#### Scenario: Respond to a missing Event
- **WHEN** an initial SUBSCRIBE without Event is handled under ordinary RFC 6665 rules
- **THEN** the peer SHOULD receive 489 and no confirmation NOTIFY.

### Requirement: Package content and policy

The framework SHALL expose headers and bodies to the package and permit application-supplied notification content and response metadata. Package policy governs admission and content. If NOTIFY carries a body, the format SHALL be allowed by the corresponding SUBSCRIBE Accept or follow package rules when Accept is absent (RFC 6665 §§3.2.1, 4.1.2.1, 5.4).

#### Scenario: Apply package media policy
- **GIVEN** a package cannot produce any NOTIFY media type offered in an initial SUBSCRIBE Accept header
- **WHEN** the package examines the offer and refuses it
- **THEN** the application SHALL be able to send the package's 406 through the SUBSCRIBE transaction without establishing a usage.

#### Scenario: Apply the package's default format
- **GIVEN** an accepted SUBSCRIBE with no Accept and a package defining a default notification format
- **WHEN** the notifier supplies a body for a corresponding NOTIFY
- **THEN** the NOTIFY SHALL use the package's applicable format.

### Requirement: Subscriber creation

Creating a subscriber with a supplied dialog, registered event and callback configuration SHALL return a usage in `NULL` with the package default interval. Attempting to create a subscriber for an unregistered event SHALL report package unavailability and return no usage.

#### Scenario: Look up a registered package
- **GIVEN** the registered package is `example` with a 90-second default
- **WHEN** a subscriber is created for `Example` and another is requested for an unregistered event
- **THEN** the first SHALL begin in `NULL` with 90 seconds and use `Example` as its Event token
- **AND** the second creation SHALL report package unavailability without returning a usage.

### Requirement: SUBSCRIBE preparation

The subscriber SHALL be able to prepare a request for its supplied dialog with its Event identity, Expires, applicable package advertisements and application-supplied headers. The default initial Event ID SHALL be opaque and distinct for coexisting generated usages of the same event on one dialog. An unspecified interval SHALL use the stored interval, and explicit preparation SHALL store the supplied interval.

#### Scenario: Prepare without sending
- **GIVEN** a new subscriber has a 90-second package default
- **WHEN** the caller prepares once with an explicit interval of 60 and again with no interval
- **THEN** both requests SHALL carry Expires 60 and the same Event identity
- **AND** the usage SHALL remain in `NULL` until submission begins.

### Requirement: Prepared request ownership

The caller SHALL own a successfully prepared SUBSCRIBE or NOTIFY and be able to edit it or release it unsent. Successful submission SHALL transfer the submitted reference and associate the request transaction with its usage. A separately retained request reference SHALL remain available under the SIP request lifetime contract.

#### Scenario: Retain a request during submission
- **WHEN** an application retains a reference to a prepared SUBSCRIBE and submits the request successfully
- **THEN** the transaction SHALL identify the submitting usage
- **AND** the separate reference SHALL remain available until released.

### Requirement: Initial SUBSCRIBE transaction state

The subscriber SHALL enter `SENT` when its first SUBSCRIBE transaction begins. Provisional responses SHALL be observable through transaction callbacks without changing `SENT`. The first successful final SHALL advance `SENT` to `ACCEPTED` and preserve state already derived from a NOTIFY.

#### Scenario: Observe response before notification
- **WHEN** the subscriber submits its initial SUBSCRIBE and receives a provisional response followed by 200 before any NOTIFY
- **THEN** the provisional SHALL be visible while the state is `SENT`
- **AND** the success SHALL move the usage to `ACCEPTED`.

#### Scenario: Observe notification before response
- **GIVEN** an early accepted NOTIFY already changed the state to `PENDING`
- **WHEN** the first SUBSCRIBE receives 200
- **THEN** the subscriber SHALL remain `PENDING`.

### Requirement: Legacy 202 reception

The subscription framework SHALL process an incoming 202 to SUBSCRIBE or NOTIFY like 200. The framework SHALL prohibit generating 202 for either method under RFC 6665 §8.3.1.

#### Scenario: Receive a legacy success
- **WHEN** a peer sends 202 to the initial SUBSCRIBE
- **THEN** the response SHALL have the same subscription effect as 200.

#### Scenario: Select a legacy response locally
- **WHEN** an application selects 202 as the response to SUBSCRIBE or NOTIFY
- **THEN** the framework SHALL prevent sending a 202 final response.

### Requirement: Initial SUBSCRIBE failure

An unsuccessful initial SUBSCRIBE SHALL end the attempt when the SIP transaction or authentication outcome is final. A handled authentication challenge SHALL permit resubmission through the dialog authentication contract with unchanged subscription identity.

#### Scenario: Challenge the initial request
- **WHEN** the initial SUBSCRIBE receives 401 and the dialog supplies applicable credentials
- **THEN** the authenticated retry SHALL use a new CSeq and preserve Event and Expires.

#### Scenario: Initial request does not complete successfully
- **WHEN** the initial attempt ends in 481, 423, an unhandled 401 or transaction timeout without an established subscription
- **THEN** the usage SHALL terminate and expose the final response or timeout through its transaction outcome.

### Requirement: Exact subscription identity

Ordinary NOTIFY matching SHALL compare Event type and optional ID byte-for-byte, including ID presence, and ignore other Event parameters. An existing subscription usage SHALL require full dialog identity. A notification proposing a new branch SHALL match the initial out-of-dialog SUBSCRIBE by Call-ID, the SUBSCRIBE From tag as its To tag, and Event identity. Its From tag SHALL identify the branch (RFC 6665 §§4.4.1, 8.2.1).

#### Scenario: Distinguish usages within one dialog
- **GIVEN** the same dialog hosts two usages of one package with IDs `a` and `b`
- **WHEN** a NOTIFY arrives with ID `b` and additional Event parameters
- **THEN** only usage `b` SHALL receive the request and its associated transaction.

#### Scenario: Reject identity mismatch
- **GIVEN** a subscription expects Event `example;id=Alpha`
- **WHEN** that dialog receives supported-event notifications with omitted ID, ID `alpha` or case-variant token `Example`
- **THEN** none SHALL be delivered to the subscription, even if a case-insensitive registry lookup recognizes the name.

#### Scenario: First NOTIFY identifies a different branch from the successful response
- **GIVEN** an initial SUBSCRIBE for a new dialog received a 200 with remote tag A and no matching notification yet
- **WHEN** an otherwise matching initial NOTIFY arrives with remote From tag B before the branch admission window closes
- **THEN** the subscriber SHALL deliver it to the initial subscription and use B when establishing that usage's dialog identity.

#### Scenario: An existing dialog receives a first notification with a foreign tag
- **GIVEN** a new usage was added to an established dialog with remote tag A
- **WHEN** the first NOTIFY presents the correct Call-ID, local tag and Event identity but remote From tag B
- **THEN** the subscriber SHALL decline to deliver it to that usage and SHALL preserve remote tag A.

### Requirement: Opt-in Event ID adoption

A subscriber explicitly configured for ID omission SHALL omit its initial ID and accept either absence or a supplied ID on a matching NOTIFY while it has no ID. When a matching NOTIFY supplies an ID, the usage SHALL adopt it and apply exact ID matching and reuse for later requests.

#### Scenario: Learn an ID from a peer
- **GIVEN** an opted-in subscriber already received a matching NOTIFY without an ID
- **WHEN** a later matching NOTIFY supplies ID `Peer`
- **THEN** subsequent SUBSCRIBE requests SHALL use `Peer`
- **AND** later NOTIFY requests with omitted ID or `peer` SHALL fail matching.

### Requirement: NOTIFY dispatch failures

The framework SHALL distinguish missing required headers, unsupported packages and unmatched identity. A missing Event SHALL receive an applicable 4xx or 5xx. An unsupported event SHALL receive 489. A supported event with no matching usage SHALL receive 481 unless another SIP error better fits. A matched request without Subscription-State SHALL receive 400. None SHALL reach the usage's NOTIFY receive callback.

#### Scenario: Dispatch invalid notifications in an established dialog
- **GIVEN** an active usage for a known event and ID
- **WHEN** separate NOTIFY requests omit Event, name an unsupported event, use the known event with an unmatched ID, and match the usage while omitting Subscription-State
- **THEN** the first SHALL receive an applicable 4xx or 5xx, the second SHALL receive 489, the third SHALL receive 481 and the fourth SHALL receive 400
- **AND** the receive callback SHALL be skipped for all four.

### Requirement: Initial subscriber dialog routes

Each admitted branch SHALL establish a new usage on completion of its first accepted nonterminal NOTIFY transaction. Its remote tag, initial remote target and route set SHALL come from that request's From tag, Contact and Record-Route in request order, including an empty route set. A usage added to an existing dialog SHALL preserve its routes. SUBSCRIBE and NOTIFY are target-refresh requests (RFC 6665 §§3.1–3.2, 4.4.1).

#### Scenario: Establish routes in either response order
- **WHEN** the initial SUBSCRIBE succeeds with Record-Route A and the first accepted nonterminal NOTIFY carries conflicting Record-Route B, in either arrival order
- **THEN** subsequent in-dialog requests SHALL use the route set from B under the dialog routing rules.

#### Scenario: Keep existing routes
- **GIVEN** a usage is added to a legacy dialog without a remote GRUU and with route set A
- **WHEN** its first accepted NOTIFY carries Record-Route B
- **THEN** subsequent dialog requests SHALL continue to use A.

#### Scenario: Establish a new route set without intermediaries
- **GIVEN** an initial SUBSCRIBE success carried a Record-Route list
- **WHEN** the first accepted nonterminal NOTIFY carries no Record-Route
- **THEN** the subscriber SHALL establish the usage with an empty route set when that transaction completes.

### Requirement: NOTIFY response selection

A matched, valid NOTIFY SHALL reach the optional subscriber callback with its request, dialog, transaction and prior state. It SHALL be possible to select final status, reason and headers, and to supply a response body when NOTIFY includes Accept. The endpoint SHALL respond promptly without waiting for user interaction. With no callback it SHALL send 200. Submission of a success precedes the state update callback (RFC 6665 §4.1.3).

#### Scenario: Accept with application response metadata
- **WHEN** an active NOTIFY carrying Accept reaches a `PENDING` subscriber and the callback selects 200 with a permitted body and headers
- **THEN** the receive callback SHALL observe `PENDING`
- **AND** the selected response SHALL be submitted before the state callback reports `ACTIVE`.

#### Scenario: Respond without a body when no acceptable types were offered
- **GIVEN** an acceptable matching NOTIFY omits Accept
- **WHEN** the subscriber responds
- **THEN** the final response SHALL carry no body and SHALL be sent without waiting for user interaction.

### Requirement: Subscriber notification state

A successfully answered NOTIFY SHALL apply the received pending, active or terminated state. An accepted extension state SHALL report `UNKNOWN` and expose the original state token. The state callback MAY report the same state on a new accepted notification. A callback-selected non-2xx SHALL preserve the prior state.

#### Scenario: Accept an extension state
- **WHEN** a subscriber accepts a matching NOTIFY with Subscription-State `Extension-State`
- **THEN** its state value SHALL be `UNKNOWN` and its state name SHALL be `Extension-State`.

#### Scenario: Reject a terminal notification
- **GIVEN** a subscriber is `ACTIVE`
- **WHEN** its receive callback sends a non-2xx for a matching terminated NOTIFY
- **THEN** the subscription SHALL remain `ACTIVE` after that response.

### Requirement: Accepted remote termination

An accepted terminated NOTIFY SHALL end the subscriber usage and expose the received termination reason, or an empty reason if omitted. A terminal notification's expiry parameter SHALL have no scheduling effect. Retry-After information SHALL remain available to the package in the received request.

#### Scenario: Apply termination despite a positive expiry
- **WHEN** the subscriber accepts `terminated;reason=probation;expires=60;retry-after=15`
- **THEN** the usage SHALL become `TERMINATED` with reason `probation` and no renewal based on the 60 seconds
- **AND** the callback SHALL have access to the retry delay of 15 seconds.

### Requirement: Subscriber expiry and renewal interval

On successful positive-duration SUBSCRIBE, the subscriber SHALL use the negotiated Expires for renewal only for the matching branch, bounded by the request and any earlier effective deadline from a NOTIFY for that exchange. Omitted Expires SHALL preserve the stored interval. An accepted active or pending NOTIFY expiry SHALL be able to shorten its branch's lease without replacing its renewal interval. Omitted NOTIFY expiry SHALL leave the deadline unchanged.

#### Scenario: Distinguish notification expiry from requested duration
- **GIVEN** a SUBSCRIBE succeeds with Expires 11
- **WHEN** the subscriber accepts `active;expires=2` and then prepares a refresh with unspecified duration
- **THEN** the deadline SHALL reflect the shorter lifetime and the prepared refresh SHALL carry Expires 11.

#### Scenario: Preserve the shorter deadline when the response arrives later
- **GIVEN** an early accepted active NOTIFY gives a lifetime of two seconds
- **WHEN** the successful response to that SUBSCRIBE subsequently grants 11 seconds
- **THEN** the two-second lifetime from the NOTIFY SHALL still govern the effective deadline
- **AND** an unspecified-duration refresh SHALL use the stored 11-second interval.

### Requirement: Subscriber renewal control

For a positive grant, the framework SHALL schedule renewal before expiry with a configurable refresh lead of five seconds by default. If the remaining time is too short for the full lead, it SHALL make renewal available within the remaining interval. At the opportunity it SHALL invoke the installed renewal callback, or submit a refresh with the stored interval when no callback is installed (RFC 6665 §4.1.2.2).

#### Scenario: Renew with the default lead
- **WHEN** the subscriber accepts `active;expires=8` with the default lead and no renewal callback
- **THEN** the framework SHALL send an in-dialog refresh at the renewal opportunity approximately three seconds later, subject to event processing.

#### Scenario: Let the application renew synchronously
- **WHEN** the renewal opportunity occurs with a callback installed
- **THEN** the callback SHALL be able to prepare and submit its own refresh during the callback
- **AND** the framework SHALL send no additional automatic refresh for that opportunity.

#### Scenario: Offer renewal within a short grant
- **GIVEN** two seconds of subscription lifetime remain and the default lead is five seconds
- **WHEN** the usage sets the renewal opportunity
- **THEN** it SHALL schedule that opportunity before the expiry deadline.

### Requirement: Subscriber Timer N

On sending SUBSCRIBE, including expiry-zero refresh, the subscriber SHALL start Timer N at 64 times SIP T1. The first valid matching NOTIFY SHALL satisfy confirmation. Expiry without confirmation SHALL end the attempt or refreshed usage. The original initial deadline SHALL still govern new branch admission after confirmation. Refresh SHALL open no branch admission window. Final refresh rejection that preserves the previous grant SHALL discharge the rejected request's wait (RFC 6665 §§4.1.2.2–4).

#### Scenario: Success arrives without a notification
- **WHEN** an initial SUBSCRIBE or a positive refresh receives 200 and no matching valid NOTIFY arrives by 64 times T1 after transmission
- **THEN** the usage SHALL terminate when Timer N expires.

#### Scenario: Early notification satisfies the wait
- **WHEN** a matching valid NOTIFY arrives before the initial SUBSCRIBE success
- **THEN** confirmation SHALL be satisfied
- **AND** the original Timer N deadline SHALL leave each established usage in effect subject to its own expiry.

### Requirement: Subscriber refresh failure

A final refresh response of 404, 405, 410, 416, 480 through 485, 489, 501 or 604 SHALL terminate the usage. Other final rejections SHALL preserve its current expiry and the last valid grant. After such a rejection, a refresh without an explicit duration SHALL use the interval of the last valid grant (RFC 6665 §4.1.2.2).

#### Scenario: Compare terminating and nonterminating refresh errors
- **GIVEN** subscriptions have unexpired grants and each requests a changed interval
- **WHEN** one receives a wire 481 and others receive wire 408 or 500
- **THEN** the first usage SHALL end and the others SHALL preserve their old deadlines.
- **AND** later unspecified-duration refreshes of those preserved usages SHALL use their last valid grants rather than the rejected intervals.

### Requirement: Subscriber unsubscription wait

The subscriber SHALL be able to send in-dialog SUBSCRIBE with Expires zero. Timer N starts when the request is sent. Its 2xx SHALL start a separate local final NOTIFY wait, default five seconds, if no terminal NOTIFY was already accepted. The first applicable timeout or terminal NOTIFY SHALL end the usage once and stop outstanding waits. Timeout in either wait SHALL expose local reason `timeout`.

#### Scenario: Receive only the unsubscribe response
- **WHEN** an active subscriber's Expires-zero request receives 200 and the final NOTIFY is absent
- **THEN** the 200 SHALL leave the usage awaiting final NOTIFY
- **AND** the first expiry of Timer N or the configured local wait SHALL end it with reason `timeout`, with no second termination when the other deadline passes.

#### Scenario: Receive the terminal notification first
- **WHEN** a subscriber accepts the terminal NOTIFY before the unsubscribe 200
- **THEN** the usage SHALL terminate on the notification
- **AND** the later 200 SHALL leave it terminated without opening another local wait.

#### Scenario: Timer N wins over the post-success wait
- **GIVEN** a zero-expiry request uses T1 of 20 ms, receives an immediate success, and has a five-second local final wait
- **WHEN** no matching final NOTIFY arrives by 64 times T1
- **THEN** Timer N SHALL end the usage once and the five-second wait SHALL be released.

### Requirement: Subscriber initial fetch state

An initial SUBSCRIBE with Expires zero SHALL request a one-time fetch. The subscriber SHALL accept the matching terminal NOTIFY before or after 200 and SHALL remain terminated after both are processed. A successful fetch SHALL establish no persistent activity or positive renewal deadline.

#### Scenario: Fetch with a terminal notification before 200
- **WHEN** a terminal NOTIFY with a package body is accepted while the initial Expires-zero request is in `SENT` and 200 arrives later
- **THEN** the body SHALL be accessible to the notification callback
- **AND** the usage SHALL move directly to `TERMINATED` and retain that state after the 200.

#### Scenario: Fetch with 200 before a bodyless terminal notification
- **WHEN** 200 arrives for an initial Expires-zero request before an acceptable bodyless terminal NOTIFY
- **THEN** the usage SHALL first become `ACCEPTED` and then `TERMINATED`
- **AND** the fetch SHALL leave no positive renewal deadline.

### Requirement: Subscriber wait after rejected NOTIFY

After sending a non-2xx response to a matched NOTIFY, the subscriber SHALL wait for a new matching valid notification for a configurable local duration, defaulting to five seconds. If the wait expires without one and the usage still allows unsubscription, the framework SHALL submit an Expires-zero SUBSCRIBE.

#### Scenario: Reject a notification without a replacement arriving
- **WHEN** the subscriber rejects a matched NOTIFY and no new matching valid NOTIFY arrives during the configured wait
- **THEN** an otherwise live usage SHALL send an in-dialog SUBSCRIBE with Expires zero.

### Requirement: CANCEL of a subscription transaction

The client SHOULD NOT send CANCEL for SUBSCRIBE or NOTIFY. If a server receives CANCEL matching a known SUBSCRIBE or NOTIFY transaction, it SHALL answer CANCEL while the original operation and subscription state continue independently (RFC 6665 §4.6).

#### Scenario: Receive CANCEL while processing SUBSCRIBE or NOTIFY
- **GIVEN** a SUBSCRIBE or NOTIFY transaction is known to the server
- **WHEN** its matching CANCEL arrives
- **THEN** the server SHALL answer CANCEL under the SIP transaction rules
- **AND** CANCEL SHALL cause neither a premature final response to the original request nor a subscription state change.

### Requirement: Notifier allocation and expiry selection

For a supported initial SUBSCRIBE, the application SHALL be able to create a notifier usage with a supplied server dialog, request and callback configuration. Its initial state SHALL be `NULL`. The generic interval SHALL be the package default if Expires is absent, or the lesser of the request and default if present, including zero.

#### Scenario: Select notifier intervals
- **GIVEN** three initial requests target a package with a 120-second default
- **WHEN** the requests omit Expires, supply 150 or supply zero, respectively
- **THEN** the allocated usages SHALL report selected intervals of 120, 120 and zero, respectively.

### Requirement: Notifier short interval rejection

A notifier MAY reject a positive initial request with 423 only when the requested interval is below 3600 seconds and below its configured minimum. An unacceptable positive refresh SHOULD receive 423. A generated 423 SHALL carry Min-Expires with the required minimum (RFC 6665 §§4.2.1.1, 4.2.1.4).

#### Scenario: Reject and report a minimum interval
- **GIVEN** the notifier requires at least 60 seconds
- **WHEN** it rejects an initial request for 30 seconds as too short
- **THEN** it SHALL send 423 with Min-Expires 60 and SHALL establish no usage.

### Requirement: Initial notifier acceptance

Ordinary positive acceptance SHALL promptly send 200 with granted Expires and permitted application headers, then immediately send current-state NOTIFY, even during pending authorization. At the API boundary, acceptance alone SHALL leave notification state unchanged. Separate preparation and submission SHALL allow early NOTIFY. The subscriber SHALL accept either delivery order (RFC 6665 §§4.1.2.4, 4.2.1.1–3).

#### Scenario: Confirm with a pending notification
- **WHEN** the package accepts a positive subscription while awaiting authorization and submits a pending NOTIFY
- **THEN** the peer SHALL receive the 200 and the distinct pending NOTIFY
- **AND** the ordinary notifier SHALL submit 200 without waiting for authorization and immediately follow it with the separate notification.
- **AND** the subscriber SHALL handle either arrival order.

#### Scenario: Inspect the initial accept operation separately
- **GIVEN** a newly allocated notifier usage with a positive interval
- **WHEN** the application accepts with a permitted additional response header before submitting its NOTIFY
- **THEN** 200 SHALL include that header and the granted Expires
- **AND** this operation SHALL leave the usage in `NULL` until the application submits the notification.

### Requirement: Notifier preparation

The notifier SHALL allow preparation of a NOTIFY on the subscription dialog using the usage's Event identity, with the current state or an explicitly supplied state and termination reason. The caller SHALL be able to supply a body before submission. Preparing pending or active state SHALL leave local subscription state unchanged.

#### Scenario: Prepare an active notification with a body
- **GIVEN** a notifier is `PENDING`
- **WHEN** the package prepares an active NOTIFY and attaches a package body
- **THEN** the caller SHALL see the prepared body and usage identity
- **AND** the notifier SHALL remain `PENDING` while the request is unsent.

### Requirement: Notification expiry and reason fields

A pending or active NOTIFY SHALL carry Subscription-State expires as remaining whole seconds of the grant, including zero near the deadline. A terminal NOTIFY SHALL omit expires and SHALL carry a supplied terminal reason. An Event header SHALL be present on generated SUBSCRIBE and NOTIFY requests and absent on their responses.

#### Scenario: Generate notifications shortly before expiry
- **WHEN** the notifier prepares a pending NOTIFY with less than one second remaining and separately prepares a terminal NOTIFY with reason `timeout`
- **THEN** the pending NOTIFY SHALL carry `expires=0`
- **AND** the terminal NOTIFY SHALL carry `terminated;reason=timeout` without expires.

### Requirement: Notifier submission state

Successful local submission of a NOTIFY SHALL apply the prepared state before the remote final response. A local submission failure before transmission SHALL leave the prior state in effect and send no NOTIFY. Transaction callbacks SHALL separately expose the result of a submitted transaction and its associated usage.

#### Scenario: Compare submission and peer result
- **GIVEN** the notifier is `PENDING`
- **WHEN** the application successfully submits an active NOTIFY and the peer responds later
- **THEN** the state SHALL become `ACTIVE` before the peer response
- **AND** the later transaction outcome SHALL be visible independently.

#### Scenario: A local submission fails before transmission
- **WHEN** submitting a prepared active NOTIFY fails locally before transmission while the usage is `PENDING`
- **THEN** no NOTIFY SHALL reach the peer and the usage SHALL stay `PENDING`.

### Requirement: Notifier refresh response selection

A matching positive in-dialog SUBSCRIBE SHALL invoke the refresh callback with the received request and proposed interval. The application SHALL be able to set the final response, reason, headers and body and respond without waiting for human approval. Success SHALL return the granted Expires, no greater than requested, and commit the new grant (RFC 6665 §§4.2.1.3–4, 4.2.2).

#### Scenario: Accept a changed interval
- **WHEN** the refresh callback accepts a matching positive request with permissible response metadata
- **THEN** the transmitted 200 SHALL include the supplied metadata and an Expires no greater than the request
- **AND** notifier expiry SHALL be based on the new grant.

### Requirement: Notifier refresh confirmation

For an ordinary accepted positive refresh the package SHALL arrange a prompt current-state NOTIFY. The framework SHALL support preparing and submitting that request from the refresh callback and SHALL send it after the successful SUBSCRIBE response. A rejected positive refresh SHALL preserve the prior grant and SHALL send no confirmation for the rejected proposal.

#### Scenario: Submit the confirmation from the refresh callback
- **WHEN** the callback accepts a positive refresh and submits its confirmation NOTIFY within the callback
- **THEN** the notifier SHALL send the successful SUBSCRIBE response before sending the NOTIFY
- **AND** the NOTIFY expiry SHALL reflect the newly granted lifetime.

#### Scenario: Reject a proposed renewal
- **WHEN** the callback chooses a final error for a positive refresh
- **THEN** the existing grant and expiry deadline SHALL remain in effect
- **AND** no success confirmation SHALL be sent for the rejected refresh.

### Requirement: Notifier in-dialog unsubscribe

A matching in-dialog SUBSCRIBE with Expires zero SHALL invoke the refresh callback with local terminated state and reason `timeout`. The framework SHALL answer 200 with Expires zero regardless of the callback's chosen status, preserving permissible custom response text, headers and body. The caller SHALL arrange a final NOTIFY with `terminated;reason=timeout` after the response.

#### Scenario: Override a callback error on unsubscribe
- **WHEN** the callback selects an error status and submits the terminal timeout NOTIFY for an in-dialog Expires-zero request
- **THEN** the notifier SHALL send 200 with Expires zero before sending the terminal NOTIFY
- **AND** both the response and notification SHALL retain their separate transaction outcomes.

### Requirement: Notifier expiry and initial fetch

Natural notifier expiry or acceptance of an initial Expires-zero fetch SHALL invoke the configured server timeout callback with the current state. The callback owns submission of the terminal timeout NOTIFY when installed. Without the callback, the generic timeout action SHALL submit `terminated;reason=timeout`. The initial fetch SHALL return 200 with Expires zero.

#### Scenario: Accept an initial fetch without a timeout handler
- **WHEN** an initial Expires-zero SUBSCRIBE is accepted with no server timeout callback installed
- **THEN** the peer SHALL receive 200 with Expires zero and a terminal timeout NOTIFY without renewal expiry.

#### Scenario: Provide the final notification in the timeout callback
- **WHEN** the server timeout callback receives an expiring active usage and submits the final timeout notification
- **THEN** the peer SHALL receive the caller's terminal NOTIFY without an additional automatic notification.

### Requirement: Notifier recovery timeout control

For recovery, the application SHALL be able to replace a notifier timeout with a relative delay in seconds. A zero delay in this recovery control SHALL cancel the timeout.

#### Scenario: Replace and cancel a recovery timeout
- **WHEN** an application sets a positive recovery timeout and then cancels it with zero before the deadline
- **THEN** the canceled recovery timeout SHALL invoke no expiry action.

### Requirement: Notifier failure removal

A final NOTIFY response of 404, 405, 410, 416, 480 through 485, 489, 501 or 604 SHALL retire the subscription. A NOTIFY transaction reaching Timer F without a final response SHOULD retire it under RFC 6665 §4.2.2. The transaction outcome SHALL distinguish a received final response from local timeout. Retirement for notification failure SHALL generate no follow-up state-change NOTIFY.

#### Scenario: Observe mandatory removal after a peer error
- **WHEN** a nonterminal NOTIFY receives final 481 or 489
- **THEN** the transaction SHALL report the received response and the usage SHALL terminate without a further NOTIFY caused by that failure.

#### Scenario: Observe local Timer F expiry
- **WHEN** no final response arrives to a nonterminal NOTIFY before Timer F expires
- **THEN** the transaction SHALL report local timeout and the usage SHOULD terminate.

### Requirement: Terminal transaction lifetime

Normal termination with a final NOTIFY SHALL allow its transaction to complete and remain associated with the usage for transaction feedback even if local state already reports `TERMINATED`. The usage SHALL cease to accept refresh or notification delivery once it has ended.

#### Scenario: Observe completion after local termination
- **WHEN** a notifier submits a final NOTIFY and the peer subsequently answers it
- **THEN** the application SHALL be able to observe the terminal transaction result with its usage association
- **AND** a later SUBSCRIBE SHALL be unable to refresh that ended usage.

### Requirement: Local termination control

Exceptional local termination SHALL end the subscription without generating a SIP request and SHALL report a state callback only when requested. A state callback SHALL support absent and nontransaction event contexts. Transaction callbacks already in progress MAY complete after local termination.

#### Scenario: Discard an allocated usage after refusal
- **WHEN** the application refuses an initial request through its SIP transaction and locally terminates the allocated usage with state reporting disabled
- **THEN** no termination callback or NOTIFY SHALL result from the local action.

### Requirement: Subscription retention and scoped context

A caller SHALL be able to retain a usage independently of its protocol lifetime and release it after inspection. Application context SHALL be scoped by subscription and module. In serial processing, transaction feedback SHALL identify the associated usage and MAY precede the corresponding state change. Callback inputs SHALL be available during the callback and separately retained through the applicable public lifetime contract to outlive it.

#### Scenario: Inspect retained context after termination
- **GIVEN** two subscriptions on one dialog have distinct context for the same module and the first is retained
- **WHEN** the first terminates
- **THEN** the caller SHALL be able to read its terminal state and its own module context before releasing the reference
- **AND** the second usage SHALL retain its own context.

### Requirement: Shared dialog survival

Ending one subscription SHALL leave other subscriptions and independent retained dialog users able to use their existing dialog. Later in-dialog requests SHALL retain the dialog identity, routing and sequence history. A late NOTIFY for the ended subscription SHALL follow unmatched-usage handling.

#### Scenario: Continue using the dialog after subscription removal
- **GIVEN** a subscriber shares a dialog with another active usage or an independent retained dialog user
- **WHEN** the first subscriber accepts a final NOTIFY or its refresh receives 481 and its holder releases it
- **THEN** another user SHALL be able to send OPTIONS with the existing dialog identity, target and advancing CSeq and receive its result
- **AND** any second matching subscription SHALL remain available for its own NOTIFY requests
- **AND** a late NOTIFY to the ended identity SHALL receive 481 under ordinary unmatched-usage processing.

### Requirement: Initial subscription branch admission

For an initial out-of-dialog SUBSCRIBE, the subscriber SHALL admit otherwise acceptable new branches as permitted by the package until the original Timer N deadline. Confirmation by one branch SHALL neither close nor restart that window. After the deadline a NOTIFY that would create a new branch SHOULD receive 481. An initially terminated branch SHALL leave no ongoing usage (RFC 6665 §§4.1.2.4, 5.4.9).

#### Scenario: Keep the original deadline after the first notification

- **GIVEN** a multi-branch package and an initial out-of-dialog SUBSCRIBE already confirmed by branch A
- **WHEN** a valid initial NOTIFY from B arrives before the original 64 × T1 deadline and one from C arrives after it
- **THEN** B SHALL establish its own usage and C SHOULD receive 481
- **AND** existing matching notifications to A and B SHALL remain eligible.

#### Scenario: Receive a terminated branch while another is eligible

- **GIVEN** a multi-branch initial request and an accepted first NOTIFY marked terminated
- **WHEN** a different branch sends a valid active NOTIFY within the same window
- **THEN** the first branch SHALL have no ongoing usage and the second SHALL establish a usage.

### Requirement: Independent subscription branch state

Admitted branches SHALL have independent dialog targets, routes, grants, expiry and package state. A SUBSCRIBE success SHALL affect only the branch matching its To tag and SHALL create no usage by itself. A matching NOTIFY SHALL affect only its own branch (RFC 6665 §§4.1.2.1–2, 4.1.3, 4.4.1).

#### Scenario: Isolate grants and target refreshes

- **GIVEN** a multi-branch initial SUBSCRIBE receives a 200 tagged A with an Expires grant, and accepts active NOTIFYs from A and B with distinct routes, Contacts and notified expiries
- **WHEN** the subscriber refreshes B and subsequently ends A
- **THEN** B's refresh SHALL use B's target, routes and renewal state without borrowing A's response grant
- **AND** ending A SHALL leave B usable with its own deadline.

#### Scenario: Keep a changed Contact on the same branch

- **GIVEN** two established branches of the same subscription attempt
- **WHEN** one branch sends a matching accepted target-refresh NOTIFY with a new Contact
- **THEN** the subscriber SHALL update only that branch's target and SHALL retain the existing branch count.

### Requirement: Package-specific subscription branches

An initial presence SUBSCRIBE SHALL admit one dialog. Further competing NOTIFYs SHALL receive 481. Initial dialog and message-summary SUBSCRIBEs SHALL admit multiple otherwise acceptable branches during the initial branch window. Packages SHALL maintain state independently on each admitted usage (RFC 3856 §6.9, RFC 4235 §3.9, RFC 3842 §3.10, RFC 6665 §5.4.9).

#### Scenario: Keep the selected presence branch

- **GIVEN** an initial presence request has selected branch B via an accepted active NOTIFY
- **WHEN** the SUBSCRIBE receives a successful response tagged A and A sends a competing NOTIFY inside the branch window
- **THEN** the response SHALL complete the transaction without replacing B
- **AND** the competing NOTIFY SHALL receive 481 without changing B's presence state.

#### Scenario: Receive independent dialog state and message summaries

- **GIVEN** separate initial dialog and message-summary SUBSCRIBEs and an admitted branch A on each
- **WHEN** otherwise valid initial NOTIFYs from their respective branches B arrive within the branch windows
- **THEN** both new notifications SHALL receive 2xx
- **AND** B's initial dialog version SHALL be processed independently of A's version
- **AND** each message summary SHALL be delivered on its corresponding usage.

### Requirement: Subscription dialog selection with GRUU

A conforming notifier SHALL use a GRUU as its local target. A subscriber targeting that device for a new usage SHALL send a new out-of-dialog SUBSCRIBE to the GRUU. With a remote target lacking a GRUU, the subscriber MAY reuse the dialog for legacy compatibility. A notifier MAY decline legacy sharing with 403. Refresh and unsubscription SHALL stay on their established subscription dialog (RFC 6665 §§4.1.2.2–3, 4.5).

#### Scenario: Target a device for a new subscription

- **GIVEN** an existing dialog whose remote Contact is a GRUU
- **WHEN** the subscriber requests a separate new subscription on that device
- **THEN** the new SUBSCRIBE SHALL target the GRUU with a fresh Call-ID and local tag and omit the existing To tag.

#### Scenario: Refresh a usage whose target is a GRUU

- **GIVEN** an established subscription dialog targeting a GRUU
- **WHEN** the subscriber refreshes or sends an Expires-zero request for that usage
- **THEN** the request SHALL retain the established dialog identity.

#### Scenario: Decline optional legacy dialog sharing

- **GIVEN** the subscriber reuses a legacy dialog to request a new usage and the notifier declines sharing
- **WHEN** the notifier handles the new request
- **THEN** it SHALL return 403 without creating the requested usage or disturbing the existing usage.
