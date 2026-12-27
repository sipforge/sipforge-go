# sip-message-waiting Specification

## Purpose
Define SIP message waiting subscriptions, raw summary notification delivery and application-supplied notifier content.

## Requirements

### Requirement: Register and prepare message waiting subscriptions

The registry SHALL advertise message-summary with application/simple-message-summary and a default of 3600 seconds. A new subscriber SHALL start in NULL. The initial draft SHALL be bodyless, carry the package offer and use the native opaque Event ID unless omitted.

#### Scenario: Prepare a request with default settings

- **WHEN** a caller prepares the first message-summary SUBSCRIBE
- **THEN** it SHALL advertise message-summary and its content type, use Expires 3600 and have no body
- **AND** preparation SHALL leave the usage in NULL

### Requirement: Use grant-based renewal and explicit removal

The subscriber SHALL renew with the current granted interval and established Event identity. Explicit Expires zero SHALL use the native fetch or unsubscription path. Admitted forked branches SHALL retain independent subscription state.

#### Scenario: Renew after a shorter grant

- **WHEN** the current grant is 300 seconds after a request for 3600
- **THEN** default renewal SHALL use 300 and the established Event identity

#### Scenario: Release an unsubscription unsent

- **WHEN** an active subscriber's zero-expiry draft is released without submission
- **THEN** the automatic renewal SHALL still use its active grant

### Requirement: Deliver accepted message waiting matches as raw SIP

The subscriber SHALL deliver matching NOTIFY as the received SIP request with unchanged counted body content and actual media. The application SHALL choose response disposition. Without a receive callback the response SHALL be 200. Unsolicited out-of-dialog requests without a usage SHALL continue to endpoint handling without a package response or a new usage.

#### Scenario: Deliver early and unsupported notification content

- **WHEN** a matching NOTIFY arrives before the initial SUBSCRIBE final response or carries incomplete summary text, another MIME type or no body
- **THEN** the application SHALL receive the actual request without summary-specific parsing

### Requirement: Admit message waiting notifiers before responding

Creation SHALL accept an omitted Accept or an offer permitting application/simple-message-summary. An incompatible offer SHALL result in an application-visible 406 outcome with response ownership left to the application. The selected initial interval SHALL use 3600 as default and ceiling and preserve smaller intervals including zero.

#### Scenario: Accept with no media offer

- **WHEN** an admissible initial request omits Accept
- **THEN** a message waiting notifier SHALL use the summary media type for an application-supplied default body

### Requirement: Prepare and remember application-supplied content

A successful explicit typed-body preparation SHALL copy that media and counted content and remember it independently of later sends or caller mutations. A typed draft SHALL preserve the supplied media even if it is ineligible for transmission. Preparation with no replacement SHALL reuse the usage's remembered content. Submission SHALL enforce applicable media and apply state separately from the peer transaction's result.

#### Scenario: Replace remembered content without sending

- **WHEN** the caller prepares a new typed body and releases the draft unsent
- **THEN** current and explicit bodyless preparations SHALL reuse the replacement byte for byte
- **AND** other usages and the current SIP state SHALL remain unaffected

### Requirement: Confirm message waiting refresh and expiry in native order

Initial positive acceptance SHALL send its response separately from the application-supplied initial NOTIFY. Default positive refresh SHALL respond and confirm with remembered content when available. Default fetch, removal and expiry SHALL submit terminal NOTIFY with reason timeout and no expires. Installed callbacks SHALL be able to own confirmation. Local termination SHALL send no request and SHALL report state only when requested.

#### Scenario: Accept a zero-expiry fetch with previously prepared content

- **WHEN** the application prepares a typed summary, releases its draft and accepts a fetch
- **THEN** the peer SHALL receive 200 with Expires zero and a separate terminal NOTIFY with the remembered body

### Requirement: Keep interpretation and summary eligibility with the application

The application SHALL control account selection, summary syntax, disclosure and summary generation. Group summaries SHALL include a bare account URI, counts SHALL be bounded by uint32, and received textual counts SHALL remain unchanged for application interpretation. The application SHALL omit optional per-message details from initial notifications and supply fresh eligible remembered content before default reuse.

#### Scenario: Replace one-time details before reuse

- **WHEN** the application replaces remembered content containing already reported details with an eligible summary
- **THEN** the next automatic confirmation and expiry SHALL use the replacement bytes without repeating those details
