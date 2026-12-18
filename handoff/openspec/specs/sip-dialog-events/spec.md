# sip-dialog-events Specification

## Purpose

Define the SIP dialog event subscriber, its view of a received dialog-info document, and the RFC 4235 rules for applications exchanging and maintaining dialog state.

## Requirements

### Requirement: Dialog event package registration

Once the endpoint subscription framework is initialized, registering the dialog event package SHALL make `dialog` available for subscriber creation and include it in the endpoint's generated Allow-Events.

#### Scenario: Advertise the registered package
- **WHEN** an endpoint registers the dialog event package and generates Allow-Events
- **THEN** the advertised events SHALL include `dialog`.

### Requirement: Dialog event subscriber initialization

The dialog subscriber SHALL accept a supplied SIP dialog and application callback configuration after package registration. A newly created usage SHALL be in `NULL` with an empty status projection.

#### Scenario: Inspect a new usage
- **WHEN** the application creates a dialog event subscriber on an existing SIP dialog with the package registered
- **THEN** the usage SHALL report `NULL` and zero projected information positions.

### Requirement: Dialog SUBSCRIBE envelope

Preparation SHALL produce a bodyless SUBSCRIBE with event token `dialog`, Accept media type `application/dialog-info+xml`, and configured application headers for initial, refresh and unsubscription requests. The caller SHALL be able to submit a prepared request or release it unsent under the generic subscription contract.

#### Scenario: Prepare requests for the dialog event usage
- **GIVEN** the application has configured an additional subscription header
- **WHEN** it prepares an initial SUBSCRIBE, a refresh and an unsubscription for the dialog event usage at their respective lifecycle stages
- **THEN** each request SHALL use SUBSCRIBE, carry the `dialog` event token, include `application/dialog-info+xml` in Accept and include the configured header
- **AND** each request SHALL have no body.

#### Scenario: Release an initial request unsent
- **WHEN** the caller prepares an initial dialog SUBSCRIBE and releases it without submission
- **THEN** no request SHALL be transmitted and the usage SHALL remain in `NULL`.

### Requirement: Dialog SUBSCRIBE Event identity

The dialog subscriber SHALL use the generic Event ID rules. By default the initial request SHALL carry an opaque ID. Opting into omission SHALL leave the initial Event value as `dialog` alone. Refresh and unsubscription SHALL reuse the usage's Event identity, including any subsequently adopted ID under the generic contract.

#### Scenario: Retain the generated subscription identity
- **WHEN** an application uses the default ID handling and prepares initial, refresh and unsubscription requests for one usage
- **THEN** each request SHALL carry `dialog` with the same opaque ID.

#### Scenario: Omit the initial ID
- **WHEN** an application configures initial Event ID omission and prepares its initial SUBSCRIBE
- **THEN** the Event value SHALL be `dialog` with no parameters.

### Requirement: Dialog SUBSCRIBE request duration

The subscriber SHALL put an explicitly requested positive interval in Expires and SHALL use Expires zero for unsubscription. An unspecified initial request interval SHALL use the configured package default, which is 600 seconds in the compatibility profile. The RFC 4235 §3.4 default for an all-dialog subscription is 3600 seconds.

#### Scenario: Use the configured client default
- **GIVEN** the compatibility profile has the 600-second package default
- **WHEN** the application prepares its initial SUBSCRIBE without an explicit interval
- **THEN** Expires SHALL be 600.

#### Scenario: Set explicit request duration
- **WHEN** the application prepares a sixty-second request and later requests unsubscription
- **THEN** the prepared requests SHALL carry Expires 60 and Expires 0, respectively.

### Requirement: Standalone dialog status parsing

The dialog status parser SHALL accept a valid full dialog-info XML document in a caller-supplied buffer with an explicit XML byte count and an extra writable byte after that count. The caller SHALL supply an allocation context.

#### Scenario: Parse a counted full document
- **GIVEN** a buffer contains a valid full dialog-info document followed by an extra writable byte and a live allocation context is available
- **WHEN** the caller parses the buffer as dialog status with the byte count of the document
- **THEN** parsing SHALL return the structured status projection for the supplied document.

### Requirement: Dialog status root metadata

For a successfully parsed full dialog-info document, both standalone parsing and the received-message status access SHALL expose the root `state` and `entity` in one information position. The document version SHALL be available through the separate document-tree interface.

#### Scenario: Read metadata from a full document
- **GIVEN** a valid document has `state="full"`, `entity="sip:alice@example.test"` and `version="7"`
- **WHEN** the caller parses it standalone and inspects a status projection produced from a matched NOTIFY carrying the same document
- **THEN** each structured result SHALL contain one information position with state `full` and entity `sip:alice@example.test`
- **AND** the structured result SHALL have no document-version field.

### Requirement: First dialog status projection

When a successfully parsed full document contains multiple `dialog` children, the sole structured information position SHALL expose the first dialog and its XML element handle. The projected position count SHALL be one regardless of how many dialog children the document contains.

#### Scenario: Project the first of two distinct dialogs
- **GIVEN** a full document contains dialog `a` followed by dialog `b`
- **WHEN** the document is successfully parsed as dialog status
- **THEN** the projection SHALL contain one position with dialog ID `a`
- **AND** its XML handle SHALL refer to the first `dialog` element.

### Requirement: Projected dialog fields

A projected dialog SHALL expose its document ID, Call-ID, local and remote tags, direction, state and duration. It SHALL also expose each participant's identity URI, display string and target URI when present. An omitted optional projected field SHALL be an empty string.

#### Scenario: Inspect a populated projected dialog
- **GIVEN** a full document contains a dialog with values for each projected field
- **WHEN** the caller reads that dialog's structured projection
- **THEN** its document ID, Call-ID, tags, direction, state, duration and both sides' identity URI, display string and target URI SHALL match the supplied values.

#### Scenario: Inspect a minimal dialog
- **GIVEN** a full document contains a dialog with only its required document ID and state
- **WHEN** the caller reads that dialog's structured projection
- **THEN** the ID and state SHALL be available and the optional projected fields SHALL be empty strings.

### Requirement: Empty full dialog document

A successfully parsed full document containing no dialogs SHALL expose its root metadata in one information position with empty dialog fields and no dialog XML handle. Successful acceptance of such a NOTIFY SHALL replace the previously populated projection.

#### Scenario: Replace an earlier populated status
- **GIVEN** an active usage has a committed status containing a dialog
- **WHEN** the usage successfully answers a matching NOTIFY carrying a valid full document with no dialog children
- **THEN** the committed status SHALL expose the new root state and entity in one position whose dialog fields are empty and whose dialog XML handle is absent.

### Requirement: Dialog document tree

The separate document-tree parser SHALL expose the XML root, its textual `version` attribute and all dialog children in source order under the XML utilities contract.

#### Scenario: Inspect the entire document
- **GIVEN** a valid full document declares version `7` and contains dialogs `a` and `b` in that order
- **WHEN** the caller parses it through the dialog document-tree operation
- **THEN** the result SHALL expose the `dialog-info` root, the textual attribute value `7` and both `dialog` children in source order.

### Requirement: Dialog status during NOTIFY reception

A matching NOTIFY carrying a valid full document SHALL make its incoming status projection available through the status getter during the application receive callback. During that callback the subscription state SHALL still be the prior subscription state.

#### Scenario: Observe the incoming projection before the subscription state changes
- **GIVEN** the subscription is `ACCEPTED` and has an application receive callback
- **WHEN** a matching NOTIFY with Subscription-State `active` and a valid full document arrives
- **THEN** the callback SHALL be able to read the incoming document's projection while the usage still reports `ACCEPTED`.

### Requirement: Dialog status commit after NOTIFY success

For a matched NOTIFY carrying a valid full document, submitting a successful response SHALL commit the incoming projection before the ensuing subscription state callback. A valid matching notification SHALL also commit when the application receive callback is absent.

#### Scenario: Observe committed status upon activation
- **GIVEN** the subscription is `ACCEPTED` and the application has installed a state callback
- **WHEN** the usage successfully answers a matching active NOTIFY containing a dialog whose state is `early`
- **THEN** the state callback SHALL observe the usage as `ACTIVE` and a status getter call SHALL expose that dialog as `early`.

#### Scenario: Commit with no receive callback
- **GIVEN** the subscriber has no application receive callback
- **WHEN** a valid matching active NOTIFY carries a valid full dialog-info document
- **THEN** the subscriber SHALL send a successful response and subsequent status access SHALL expose the committed projection.

### Requirement: Dialog subscription lifecycle

The generic subscription and SIP dialog contracts SHALL govern dialog event submission, renewal and termination. The package SHALL support graceful unsubscription with Expires zero and expose a separate local force-termination operation.

#### Scenario: Establish and gracefully end a usage
- **WHEN** an initial SUBSCRIBE receives 200 before NOTIFY, a matching active NOTIFY is accepted, and a successful zero-expiry SUBSCRIBE is followed by an accepted bodyless terminal NOTIFY
- **THEN** the usage SHALL report `ACCEPTED`, then `ACTIVE`, then `TERMINATED` at the respective stages.

#### Scenario: Force local termination
- **GIVEN** a live dialog event subscription
- **WHEN** the application invokes local force termination under the generic subscription contract
- **THEN** the local dialog event usage SHALL terminate.

### Requirement: Application-composed dialog notifications

An application SHALL be able to use a generic notifier usage for the registered `dialog` event, supply its own dialog-info XML as `application/dialog-info+xml` and explicitly submit the resulting NOTIFY. The application owns notification content and selection of the dialogs to disclose.

#### Scenario: Submit application-selected dialog status
- **GIVEN** the application has created a generic server subscription for an admitted dialog SUBSCRIBE
- **WHEN** the application supplies a dialog-info XML body and submits a prepared NOTIFY
- **THEN** the generic notifier SHALL send the application-supplied document with the dialog Event identity and declared media type.

### Requirement: RFC 4235 dialog-info document format

In the RFC 4235 profile, use UTF-8 XML 1.0 with a `dialog-info` root in `urn:ietf:params:xml:ns:dialog-info` and `entity` URI, nonnegative 32-bit `version` and `full` or `partial` state. Each dialog SHALL have an ID unique among all current dialogs of that UA, retain it through early-to-confirmed transition, and carry state `trying`, `proceeding`, `early`, `confirmed` or `terminated` (RFC 4235 §§4–4.4).

#### Scenario: Send the dialog-info media type for an empty resource view
- **WHEN** an application sends an initial full dialog-info document for a resource with no visible dialogs
- **THEN** the body SHALL have the dialog-info root and namespace, the resource URI, a version and `state="full"`, with zero dialog children.

#### Scenario: Send a partial document
- **WHEN** an application sends a partial document for a resource with a newly confirmed dialog
- **THEN** the body SHALL have `state="partial"` and the dialog SHALL carry an ID unique among the current dialogs and a `state` child containing `confirmed`.

#### Scenario: Retain a dialog ID across partial reports
- **GIVEN** two current dialogs of a UA use distinct identifiers
- **WHEN** the notifier reports an early dialog as confirmed in a subsequent partial document
- **THEN** the confirmed dialog SHALL keep its own previous ID and SHALL remain distinct from the other dialog.

### Requirement: RFC 4235 notification media

An application exchanging dialog event notifications under RFC 4235 §3.5 SHALL support `application/dialog-info+xml`. An explicit dialog SUBSCRIBE Accept SHALL include that type. For a dialog SUBSCRIBE with no Accept, the notifier SHALL use that type when it sends a document body.

#### Scenario: Supply the default notification media type
- **GIVEN** an admitted dialog SUBSCRIBE omitted Accept
- **WHEN** the notifier sends a corresponding NOTIFY with a dialog-info body
- **THEN** the body SHALL use `application/dialog-info+xml`.

### Requirement: RFC 4235 full notification baseline

Under default RFC 4235 notification policy, an application notifier sending a dialog-info body in response to a SUBSCRIBE SHALL describe the full visible state. It SHALL also use full state when no dialogs are visible. For other notifications the application MAY send only the changed dialogs (RFC 4235 §3.3).

#### Scenario: Synchronize a visible dialog set after subscription
- **GIVEN** a resource has multiple dialogs visible to the subscriber
- **WHEN** the application prepares a dialog-info document in response to an admitted SUBSCRIBE under default notification policy
- **THEN** the document SHALL have `state="full"` and contain every dialog visible to that subscriber.

#### Scenario: Report that no dialogs remain visible
- **WHEN** an application notifier under default policy sends a document for a resource with no visible dialogs
- **THEN** the document SHALL have `state="full"` and contain no dialog children.

### Requirement: RFC 4235 dialog document version generation

An application acting as an RFC 4235 notifier SHALL start at version zero for each subscription and increment the version by one for each new dialog-info document it sends on that subscription. A change suppressed from notification SHALL consume no version (RFC 4235 §§3.3, 4.1).

#### Scenario: Version two independent notification streams
- **WHEN** the application sends a first document on each of two subscriptions, suppresses a change on the first and then sends a new document on the first
- **THEN** each first document SHALL use version 0 and the next document on the first subscription SHALL use version 1.

### Requirement: RFC 4235 coherent dialog view

An application maintaining an RFC 4235 dialog view SHALL track it per subscription, keyed by dialog ID. An accepted full document SHALL replace the entire view. An accepted partial document SHALL add or replace the listed IDs and keep unmentioned entries. The application MAY remove entries reported as terminated (RFC 4235 §4.3).

#### Scenario: Apply a partial update
- **GIVEN** the view contains dialogs `a` and `b`
- **WHEN** the application accepts a partial update with a changed `a` and new `c`
- **THEN** the view SHALL contain the new values for `a` and `c` and preserve `b`.

#### Scenario: Apply an empty full document
- **GIVEN** the view contains one or more dialogs
- **WHEN** the application accepts a full document with zero dialogs
- **THEN** the view SHALL be empty.

### Requirement: RFC 4235 coherent view receive version

An application maintaining an RFC 4235 dialog view SHALL initialize its version from the first accepted document, process documents at higher versions and discard lower versions. For a forward jump, it SHALL process the received document and record its version. If that document is partial, it SHOULD request a refresh to obtain full state (RFC 4235 §4.3).

#### Scenario: Apply a partial update after a version gap
- **GIVEN** the application has recorded version 4 on one subscription
- **WHEN** it receives a valid partial document at version 7 on that subscription
- **THEN** it SHALL apply the partial update and record version 7
- **AND** it SHOULD request a subscription refresh to obtain full state.

#### Scenario: Ignore a lower version
- **GIVEN** the first accepted document on a subscription had version 5
- **WHEN** a valid document at version 4 arrives on the same subscription
- **THEN** the application SHALL discard it and preserve the view and version 5.

#### Scenario: Replace the view on a full document after a version gap
- **GIVEN** the application has recorded version 4 on one subscription
- **WHEN** it receives a valid full document at version 7 on that subscription
- **THEN** it SHALL replace the view with the new full document and record version 7.
