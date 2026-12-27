## Purpose

Define the SIP event package registry, lexical subscription fields and initial subscriber and notifier admission contracts.

## ADDED Requirements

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
