## ADDED Requirements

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
