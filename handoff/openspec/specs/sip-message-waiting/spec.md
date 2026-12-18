# sip-message-waiting Specification

## Purpose

This capability binds the SIP message waiting event package to dialog subscriptions and lets applications supply and consume message-summary notification content.

## Requirements

### Requirement: Message waiting package registration

Successful initialization SHALL register `message-summary` with the endpoint's SIP event framework and associate it with the supported notification media type `application/simple-message-summary` and a default interval of 3600 seconds (RFC 3842 §§3.1, 3.4–3.5).

#### Scenario: Initialize message waiting

- **WHEN** the package is initialized successfully on an endpoint
- **THEN** the event framework SHALL advertise and resolve `message-summary`
- **AND** the resolved package SHALL advertise `application/simple-message-summary` and the 3600-second default.

### Requirement: Initial subscriber request

The package SHALL create a subscriber on a supplied dialog in `NULL` with its default interval. Its initial SUBSCRIBE SHALL use the framework Event identity and advertisements, include `Accept: application/simple-message-summary`, and contain no package body or package-defined Event parameters (RFC 3842 §§3.1–3.5).

#### Scenario: Prepare a default initial request

- **WHEN** a caller creates a subscriber and prepares its first SUBSCRIBE with unspecified expiry and default Event ID options
- **THEN** the usage SHALL remain in `NULL` while the request is unsent
- **AND** the request SHALL carry `Event: message-summary` with an opaque generated `id`, `Expires: 3600`, `Accept: application/simple-message-summary`, and an Allow-Events entry for `message-summary`
- **AND** the request SHALL have no body.

#### Scenario: Suppress the generated Event ID

- **WHEN** the caller prepares the first message waiting SUBSCRIBE for a usage configured to suppress the Event ID
- **THEN** the Event header SHALL identify `message-summary` without an `id` parameter.

### Requirement: Subscriber renewal and zero expiry

A default positive renewal SHALL reuse the established Event identity and current grant. An explicit zero expiry SHALL request a one-time fetch on initial submission or unsubscription on an established usage, subject to the SIP event subscriptions contract.

#### Scenario: Renew for the granted interval

- **GIVEN** a message waiting usage requested 3600 seconds and received a grant of 300 seconds
- **WHEN** the default subscriber renewal is sent
- **THEN** the refresh SHALL carry `Expires: 300` and preserve the established Event identity.

#### Scenario: Use zero for fetch and unsubscribe

- **WHEN** the caller submits an initial SUBSCRIBE with zero expiry and separately submits a refresh with zero expiry on an established message waiting usage
- **THEN** the first request SHALL initiate a one-time fetch with no positive renewal deadline
- **AND** the second request SHALL initiate unsubscription and follow the framework's final NOTIFY wait.

### Requirement: Raw notification delivery

A matching valid NOTIFY SHALL be available to the installed receive callback as its received SIP request, including the actual media type and unchanged body octets when present. Message waiting dispatch SHALL leave summary syntax and body media admission to the receiving application.

#### Scenario: Receive a summary before the initial response

- **WHEN** a valid matching NOTIFY with a well-formed summary arrives after initial SUBSCRIBE submission but before its final response
- **THEN** the receive callback SHALL have access to `application/simple-message-summary` and the exact summary body octets.

#### Scenario: Receive a body without a summary status line

- **WHEN** a valid matching NOTIFY carries `application/simple-message-summary` with a text body lacking a `Messages-Waiting` line
- **THEN** the callback SHALL receive that body unchanged.

#### Scenario: Receive another body media type

- **WHEN** a valid matching NOTIFY carries a `text/plain` body
- **THEN** its callback SHALL see `text/plain` and the original body.

#### Scenario: Receive a bodyless request

- **WHEN** a valid matching NOTIFY carries no body
- **THEN** its callback SHALL receive the request with its body absent.

### Requirement: Subscriber response disposition

The message waiting subscriber SHALL use the framework's callback response selection for valid matching NOTIFY requests and SHALL respond with 200 when no receive callback is installed.

#### Scenario: Reject the received media type

- **GIVEN** the subscriber is active
- **WHEN** its callback selects 415 for a matching terminal NOTIFY with a `text/plain` body
- **THEN** the peer SHALL receive 415 and the subscriber SHALL retain its prior state under the framework contract.

#### Scenario: Use the default response

- **WHEN** a valid matching NOTIFY reaches a subscriber with no receive callback
- **THEN** the peer SHALL receive 200.

### Requirement: Out-of-dialog unsolicited notification

An out-of-dialog `message-summary` NOTIFY with no corresponding usage SHALL remain available to endpoint-level handling. The low-level package SHALL neither create a usage nor invoke a subscription callback or submit its own response for that request. Requests within subscription routing remain subject to the framework's identity and dispatch contract.

#### Scenario: Offer an unsolicited summary to the endpoint application

- **WHEN** an endpoint receives a valid out-of-dialog NOTIFY with a well-formed message summary but no associated subscription
- **THEN** the endpoint application SHALL be able to handle the request
- **AND** the message waiting package SHALL produce no new usage, subscription callback or response.

### Requirement: Notifier media offer

Creating a message waiting notifier from an initial SUBSCRIBE and its server dialog SHALL accept an omitted Accept or an offer of `application/simple-message-summary`, subject to ordinary admission. An offer containing only `text/plain` SHALL yield a creation failure mapped to 406. The application controls the wire response. An RFC 3842 notifier supplying content for a request without Accept SHALL use `application/simple-message-summary`.

#### Scenario: Create a notifier without an Accept offer

- **WHEN** a supported initial message waiting SUBSCRIBE omits Accept and the application creates a notifier with its server dialog
- **THEN** creation SHALL permit use of `application/simple-message-summary`.

#### Scenario: Create a notifier with an exact summary offer

- **WHEN** an otherwise admissible initial SUBSCRIBE offers only `application/simple-message-summary` and the application creates a notifier with its server dialog
- **THEN** creation SHALL succeed.

#### Scenario: Create a notifier with an incompatible offer

- **WHEN** the initial SUBSCRIBE offers only `text/plain` and the application attempts to create a notifier
- **THEN** creation SHALL return an unacceptable-media result mapped to 406 and SHALL send no response on its own
- **AND** the application SHALL be able to send 406 through the SUBSCRIBE transaction.

### Requirement: Notifier expiry selection

The framework's initial notifier interval selection SHALL use 3600 seconds as the message waiting default and cap, preserving a smaller requested interval including zero.

#### Scenario: Select the initial interval

- **WHEN** four otherwise supported initial SUBSCRIBE requests omit Expires or respectively request 7200, 120 and zero seconds
- **THEN** the corresponding selected intervals SHALL be 3600, 3600, 120 and zero seconds.

### Requirement: Initial positive synchronization

The application SHALL supply the current summary and promptly submit the separate initial NOTIFY for an accepted positive subscription (RFC 3842 §§3.5–3.6, 3.8). Positive acceptance alone SHALL send the SUBSCRIBE response and leave the notification state unchanged. Initial synchronization content SHALL omit optional per-message header groups.

#### Scenario: Accept and send the initial summary

- **GIVEN** a newly created notifier has a positive selected interval
- **WHEN** the application accepts SUBSCRIBE and then prepares and promptly submits its initial active NOTIFY containing the current summary
- **THEN** the peer SHALL receive a successful SUBSCRIBE response and a distinct NOTIFY with the supplied summary
- **AND** acceptance alone SHALL leave the usage in `NULL` until the application submits the notification.

### Requirement: Explicit notification preparation

The notifier SHALL allow preparation of a NOTIFY with an explicit subscription state and a caller-selected reason where applicable. When supplying new content, the caller MUST supply its media type and counted body together. The prepared request SHALL capture that media type and the supplied octets independently of later changes to the caller's buffers.

#### Scenario: Prepare an application terminal notification

- **WHEN** the application prepares a terminated NOTIFY with explicit reason `timeout` and a typed, counted body and then changes the original body buffer
- **THEN** the prepared request SHALL carry `terminated;reason=timeout` without expires
- **AND** it SHALL retain the original media type and body octets.

### Requirement: Application-selected notification media type

The explicit preparation operation SHALL retain the supplied media type without substituting the negotiated summary format. The application MUST select a format allowed by the corresponding SUBSCRIBE under the SIP event package rules.

#### Scenario: Inspect application-supplied media type before submission

- **GIVEN** the subscriber offered only `application/simple-message-summary`
- **WHEN** the application prepares a NOTIFY with a `text/plain` body
- **THEN** the prepared request SHALL retain `text/plain` and the supplied octets.

### Requirement: Remembered notification content

A successful preparation with an explicit typed body SHALL replace the remembered media type and body of that usage, including when the prepared request is released unsent. An explicit preparation without new content and a current-state preparation SHALL both reuse remembered content if available.

#### Scenario: Remember content from a discarded notification

- **GIVEN** the usage has previously sent summary A
- **WHEN** the application prepares summary B with its media type, releases the request unsent, and then prepares both a current-state NOTIFY and an explicit NOTIFY without new content
- **THEN** both new requests SHALL carry the media type and body of summary B
- **AND** summary B's discarded preparation SHALL have caused no transmission or subscription state transition.

#### Scenario: Keep content per usage

- **GIVEN** two message waiting usages each remember a different typed body
- **WHEN** a current-state NOTIFY is prepared for each usage
- **THEN** each request SHALL use only the content remembered by its own usage.

### Requirement: Notification submission and retirement

The SIP event subscriptions and non-INVITE transaction contracts SHALL govern state application on NOTIFY submission, callback lifetime and transaction outcomes. Normal termination SHALL retain the association between the final NOTIFY transaction and its usage through completion.

#### Scenario: Distinguish preparation, submission and peer result

- **GIVEN** a pending notifier has an active NOTIFY prepared
- **WHEN** the application submits the NOTIFY successfully and the peer responds later
- **THEN** state SHALL stay pending before submission and become active on submission
- **AND** the transaction result SHALL be observable separately when it becomes available.

#### Scenario: Complete a final notification transaction

- **WHEN** a successfully submitted terminal NOTIFY receives its final response
- **THEN** the terminal transaction result SHALL identify the ended usage
- **AND** that usage SHALL be unavailable for subsequent refresh.

### Requirement: Positive refresh confirmation

A matching positive refresh without an application refresh callback SHALL receive a successful response followed by current-state NOTIFY with the usage's remembered content, if any. An installed refresh callback SHALL be able to select permitted response metadata and arrange the confirmation.

#### Scenario: Refresh using remembered content

- **GIVEN** an active usage has remembered a typed summary and has no refresh callback
- **WHEN** a matching positive SUBSCRIBE refresh is accepted
- **THEN** the peer SHALL receive the successful SUBSCRIBE response followed by a current-state NOTIFY carrying the remembered summary.

#### Scenario: Confirm a refresh with application content

- **WHEN** an installed refresh callback accepts the refresh, selects permitted response metadata, and submits a confirmation with new typed content
- **THEN** the peer SHALL receive the selected metadata in the successful response and the callback's content in the following NOTIFY.

### Requirement: Default terminal notification

The default notifier actions on accepted initial fetch, matching Expires-zero refresh and natural expiry SHALL submit terminal NOTIFY with reason `timeout` and remembered typed content when available. The application SHALL supply the current summary for an initial fetch (RFC 3842 §3.8). Terminal NOTIFY SHALL omit expires. An accepted fetch or zero refresh SHALL return 200 with Expires zero.

#### Scenario: Accept an initial fetch with a prepared summary

- **GIVEN** the application prepared the current summary for the new usage and released that request unsent
- **WHEN** it accepts the initial Expires-zero request with the default timeout action
- **THEN** the notifier SHALL send 200 with Expires zero and a separate `terminated;reason=timeout` NOTIFY with the remembered typed summary.

#### Scenario: End an established usage using remembered content

- **GIVEN** an established notifier remembers a typed summary
- **WHEN** a matching Expires-zero refresh or natural expiry triggers its default terminal action
- **THEN** the resulting NOTIFY SHALL carry `terminated;reason=timeout` and the remembered content.

### Requirement: Application-owned terminal notification

When an installed refresh or timeout callback owns a terminal notification for unsubscription, fetch or expiry, the application SHALL explicitly supply the `timeout` reason in the terminal NOTIFY before sending.

#### Scenario: Prepare the terminal reason in the unsubscribe callback

- **GIVEN** an application refresh callback is handling an accepted zero-expiry refresh
- **WHEN** it prepares and submits the explicit terminal NOTIFY with reason `timeout`
- **THEN** that request SHALL expose `terminated;reason=timeout`.

### Requirement: Local termination

Exceptional local termination SHALL follow the SIP event subscriptions contract, ending the usage without a SIP request and with a local state notification only when requested.

#### Scenario: End a usage locally without a state callback

- **WHEN** the application terminates a message waiting usage locally with state reporting disabled
- **THEN** the usage SHALL end without sending NOTIFY or invoking a termination state callback.

### Requirement: Message-summary format responsibility

Applications generating or interpreting `application/simple-message-summary` SHALL apply RFC 3842 §§3.5, 5.2 and 7.2. This MIME type has no registered parameters. Its case-insensitive text grammar uses CRLF line endings, a required `Messages-Waiting` yes/no status, a `Message-Account` URI required for groups and aliases, and optional context lines with new and old counts and an optional urgent pair. Senders MUST cap each count at 4294967295. Interpreting receivers SHALL saturate larger counts.

#### Scenario: Generate a group summary

- **WHEN** a conforming generator produces a summary for a group mailbox
- **THEN** the summary SHALL begin with `Messages-Waiting: yes` or `Messages-Waiting: no` and include `Message-Account` with its bare absolute URI
- **AND** any message-context line SHALL carry decimal new and old counts and MAY include the parenthesized urgent new and old counts.

#### Scenario: Interpret an overflowing count

- **WHEN** an application interprets a summary count of 4294967296 under RFC 3842
- **THEN** its interpreted count SHALL be 4294967295
- **AND** the package's received body SHALL still expose the unchanged decimal text.

### Requirement: Optional per-message headers

An RFC 3842 §3.5 summary generator SHALL omit per-message header groups from the initial NOTIFY, including one-time fetch. After initial synchronization it MAY append those groups after a blank line. Those groups SHALL use SIP extension-style fields and describe only messages added since the preceding notification. Header selection SHALL be configurable by the administrator.

#### Scenario: Include details for a newly added message

- **GIVEN** initial synchronization has completed and a message has arrived since the preceding notification
- **WHEN** the generator includes optional details for that message
- **THEN** the details SHALL follow the summary and a blank line, use the configured SIP extension-style fields, and exclude details of messages that predate the preceding notification.

#### Scenario: Omit details from initial notifications

- **GIVEN** a mailbox has new messages when an initial subscription or one-time fetch is accepted
- **WHEN** the generator supplies the summary for the initial NOTIFY
- **THEN** the summary SHALL omit optional per-message header groups.

### Requirement: Mailbox policy boundary

The package SHALL expose content through the SIP request and subscription interfaces. It SHALL provide no automatic summary parser, mailbox state model, account selection, summary synthesis or mailbox retry policy. SIP renewal, expiry and transaction handling SHALL follow the common framework.

#### Scenario: Leave summary interpretation to the application

- **WHEN** a matching notification supplies a valid waiting flag, mailbox URI and message counts
- **THEN** the package SHALL expose them as raw content without independently reporting parsed fields, changing an account's mailbox or scheduling a mailbox retry.

### Requirement: Message-summary eligibility before default reuse

The application SHALL supply current, media-permitted content before a default action reuses a remembered RFC 3842 summary. A new NOTIFY SHALL omit optional per-message details already reported on that usage. The application SHALL be able to replace remembered content by preparing a fresh typed summary and releasing it unsent, or supply current content through its own notification callbacks. The helper SHALL reuse the supplied bytes unchanged (RFC 3842 §3.5).

#### Scenario: Refresh and expire after reporting one-time details

- **GIVEN** a usage has sent a summary with optional per-message details and no more messages have arrived
- **WHEN** the application prepares a current typed summary without the details and releases it unsent before a default positive refresh and later natural expiry
- **THEN** the refresh confirmation and terminal NOTIFY SHALL carry the replacement summary unchanged
- **AND** neither SHALL repeat the old per-message details.

#### Scenario: Replace an ineligible remembered media type

- **GIVEN** a discarded preparation stored a media type outside the applicable media offer
- **WHEN** the application replaces it with a permitted typed summary before a default refresh confirmation
- **THEN** that confirmation SHALL carry the replacement media type and body.
