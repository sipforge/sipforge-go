## ADDED Requirements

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
