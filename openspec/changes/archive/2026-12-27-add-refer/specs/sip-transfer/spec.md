## Purpose

Define REFER signaling, its implicit result subscription and application control of the referred action.

## ADDED Requirements

### Requirement: Register and prepare the REFER profile

An enabled transfer endpoint SHALL advertise REFER and register refer with message/sipfrag. A prepared REFER SHALL address the supplied recipient separately from its single Refer-To URI. It SHALL have one Contact and offer message/sipfrag in Accept. Refer-To SHALL use name-address form when the URI contains a literal comma, semicolon or question mark. Preparation SHALL send no request.

#### Scenario: Prepare a REFER with a query URI

- **WHEN** a caller prepares REFER with a URI containing a header query
- **THEN** the request SHALL carry one bracketed Refer-To and one Contact, and SHALL remain unsent

### Requirement: Validate incoming Refer-To cardinality

The recipient SHALL recognize Refer-To and its compact name r. Missing, invalid or repeated Refer-To SHALL receive 400. A valid URI and any optional REFER body SHALL be exposed for application policy.

#### Scenario: Receive both long and compact Refer-To

- **WHEN** a new REFER includes both Refer-To and r
- **THEN** the recipient SHALL answer 400 without creating a transfer usage

### Requirement: Select REFER dialog and identify an associated call

A REFER that could create a subscription to a peer that provided a GRUU SHALL use a new dialog and omit To tag. An explicit legacy profile MAY reuse a dialog whose peer did not provide a GRUU. A fresh request identifying an existing call SHALL carry Target-Dialog with recipient-oriented tags. A mismatched or incomplete identifier SHALL provide no matching dialog for application authorization.

#### Scenario: Use a new dialog even with suppression proposed

- **WHEN** a transfer for a GRUU peer includes a generic Refer-Sub proposal
- **THEN** the request SHALL have no To tag and SHALL identify the call through Target-Dialog
- **AND** the implicit helper SHALL continue awaiting results

### Requirement: Separate REFER acceptance from transfer action

The accepting UA SHALL use 200 and include Contact with a GRUU in the RFC 7647 profile. Received 202 SHALL count as acceptance with its actual code exposed. An unsuccessful initial REFER SHALL end its unestablished attempt and retain the transaction outcome. A successful response SHALL leave the referenced action and original call under application control.

#### Scenario: Accept without acting

- **WHEN** the application accepts REFER and has not approved acting on the supplied URI
- **THEN** the response SHALL signal acceptance and no referred action or original call termination SHALL be performed

### Requirement: Admit early reports and independent branches

The subscriber SHALL be able to accept a matching first NOTIFY before the REFER response. Forked out-of-dialog usages SHALL retain independent report and subscription state. The notifier-selected interval SHALL come from Subscription-State for active or pending reports. An initial REFER and its response SHALL carry no negotiated refer subscription duration.

#### Scenario: Report before the REFER response

- **WHEN** a matching active NOTIFY carrying a provisional fragment arrives before the REFER final
- **THEN** the subscriber SHALL deliver it and respond through the event usage

### Requirement: Validate SIP fragments independently of notification responses

A refer NOTIFY SHALL carry message/sipfrag and a complete status snapshot beginning with a SIP/2.0 response line. An omitted version SHALL mean 2.0. Valid fragments MAY carry additional permitted fields. The callback SHALL expose the raw body and embedded status separately from its NOTIFY response.

#### Scenario: Accept a report of transfer failure

- **WHEN** a matching report carries an embedded final failure
- **THEN** the callback SHALL receive its original type and bytes and MAY acknowledge the NOTIFY with 200

### Requirement: Prepare current and terminal refer status

The notifier SHALL prepare separately submitted reports with the supplied or standard reason and CRLF status line. Current preparation SHALL repeat the last reported fragment on an active usage. The default progress policy SHALL permit coalescing intermediate results. Both successful and unsuccessful normal terminal reports SHALL use reason noresource and MAY be sent as the first NOTIFY.

#### Scenario: Send the final report first

- **WHEN** the action finishes before a provisional report is needed
- **THEN** the notifier SHALL be able to send the final status with terminated and reason noresource

### Requirement: Correlate refer notifications and refresh by REFER CSeq

A refer usage SHALL use its dialog and REFER CSeq identity. A notification of the first usage MAY omit the ID. Later usages on a dialog SHALL identify their respective REFER CSeq. Refresh and removal SHALL always carry the corresponding CSeq as Event ID. An unmatched refer SUBSCRIBE SHALL receive 403 in the implicit-only profile. Subscription removal SHALL leave any referred action under application control.

#### Scenario: Refresh a usage whose initial report omitted the ID

- **WHEN** an accepted first report omits its ID and the application later refreshes the usage
- **THEN** SUBSCRIBE SHALL carry the initial REFER CSeq as its Event ID
