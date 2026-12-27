# sip-dialog-events Specification

## Purpose
Define dialog event subscriptions, dialog-info XML and application-controlled dialog views for RFC 4235.

## Requirements

### Requirement: Register and prepare dialog event subscriptions

Registration SHALL advertise dialog and make its subscriber and generic notifier available. A new subscriber SHALL start in NULL with no status. Prepared requests SHALL carry the usage Event identity, dialog-info Accept and configured headers, have no body, and remain unsent until submitted.

#### Scenario: Prepare then release a dialog SUBSCRIBE

- **WHEN** a caller prepares then releases an initial request without submission
- **THEN** the usage SHALL remain in NULL and the network SHALL receive no request

#### Scenario: Reuse the usage identity and headers

- **WHEN** a caller prepares requests for initial subscription, refresh and removal
- **THEN** they SHALL reuse the usage Event identity and include its configured headers
- **AND** default creation SHALL generate an opaque ID and omission SHALL be configurable

### Requirement: Select dialog SUBSCRIBE duration and branch lifecycle

Initial expiry SHALL default to 3600 seconds with a 600-second compatibility choice. The caller SHALL be able to request a positive expiry or zero. The initial branch window SHALL admit otherwise acceptable forks. Native SIP rules SHALL apply independently to the admitted branches. The caller SHALL be able to remove a branch through SUBSCRIBE or explicitly terminate the local usage.

#### Scenario: Establish and end an accepted subscription

- **WHEN** a successful initial SUBSCRIBE precedes the accepted active NOTIFY, and a successful zero-expiry request is followed by accepted terminal NOTIFY
- **THEN** the branch SHALL report ACCEPTED, ACTIVE and TERMINATED in sequence

#### Scenario: Accept independent forks

- **WHEN** two matching NOTIFYs on distinct branches arrive inside the initial window
- **THEN** both branches SHALL be eligible and SHALL retain independent status

### Requirement: Read exact-length dialog-info documents

Parsing SHALL read exactly the supplied span and SHALL preserve ordered XML elements and textual version in a separate tree. The document SHALL require UTF-8 XML 1.0, the RFC dialog-info namespace, an entity URI, a uint32 version, full or partial state, unique dialog IDs and recognized dialog states. The typed status SHALL contain root metadata and at most the first dialog and its XML handle. Missing optional fields SHALL be empty strings.

#### Scenario: Parse a counted full document

- **WHEN** a full dialog document in an exact-sized buffer contains dialog a followed by dialog b
- **THEN** the status SHALL expose one position for dialog a with its element and the root metadata
- **AND** the separate tree SHALL expose the textual version and both dialogs in order

#### Scenario: Parse an empty full document

- **WHEN** a valid full document contains no dialogs
- **THEN** the status SHALL contain one root metadata position with no dialog handle and empty dialog fields

### Requirement: Publish accepted dialog status before subsequent state callbacks

The receive callback SHALL have the parsed candidate and the prior SIP state. A successful response write SHALL make the complete document visible on its branch before the resulting state callback, including when no receive callback is installed. A bodyless NOTIFY SHALL retain the last document. A rejected or unwritten response SHALL preserve committed status. Published documents SHALL be independently readable after callback return.

#### Scenario: Observe the candidate and then committed status

- **WHEN** an accepted usage receives an active NOTIFY containing an early dialog
- **THEN** the receive callback SHALL observe the candidate and ACCEPTED state
- **AND** the resulting ACTIVE callback SHALL observe the committed early dialog

#### Scenario: Accept an empty replacement

- **WHEN** an active usage with a populated document successfully answers an empty full document
- **THEN** its committed root metadata SHALL describe the replacement and its projected dialog SHALL be absent

### Requirement: Allow applications to compose RFC dialog notifications

An application SHALL be able to use a generic notifier with its supplied application/dialog-info+xml body, including a request that omitted Accept. The application SHALL control selected dialogs. Typed composition SHALL emit bounded UTF-8 XML with the specified version and stable provided IDs. The default application policy SHALL use full state in response to SUBSCRIBE and for an empty view, and start each outgoing version stream at zero and increment only for documents sent.

#### Scenario: Transmit full and partial status with application versions

- **WHEN** an application sends initial full documents on two usages, suppresses one update, then sends a partial change
- **THEN** each initial document SHALL have version zero and the changed stream SHALL use version one
- **AND** a reported dialog SHALL retain the application-selected ID as it changes from early to confirmed

### Requirement: Apply accepted documents to a coherent dialog view

An application SHALL be able to maintain a bounded view per subscription. The first accepted document SHALL establish its version. A higher full version SHALL replace all entries and a higher partial version SHALL only replace or add listed IDs. Older and duplicate versions SHALL preserve the view. A partial forward gap SHALL indicate a refresh to obtain full state. The application SHALL be able to remove terminated entries.

#### Scenario: Merge a partial update after a version gap

- **WHEN** a view at version four contains a and b and applies version seven updating a and adding c
- **THEN** it SHALL keep b, replace a, add c, record version seven and indicate a refresh
- **AND** a later accepted empty full document SHALL clear all rows
