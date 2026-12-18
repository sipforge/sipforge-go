# sip-presence Specification

## Purpose

Define the SIP presence event package, full-state notification content, and the PIDF, legacy XPIDF, and typed RPID document operations used by applications and SIP peers.

## Requirements

### Requirement: Presence package registration

Registering presence on an endpoint SHALL make the canonical token `presence` available to its SIP event framework and advertise `application/pidf+xml` followed by `application/xpidf+xml`. An originating presence SUBSCRIBE SHALL use the canonical token. The Event identity carried by a NOTIFY SHALL match its subscription under the event framework contract (RFC 3856 §§6.1–6.2 and RFC 6665 §§3.2.1, 8.2.1).

#### Scenario: Inspect endpoint capabilities
- **WHEN** presence is registered on an endpoint
- **THEN** the event framework SHALL list `presence` and the package SHALL report PIDF followed by XPIDF.

### Requirement: Presence subscriber creation

The presence subscriber creation operation SHALL take a dialog and optional application callbacks. A new usage SHALL have empty presence status and SIP subscription state NULL. The operation SHALL support requesting omission of the generic Event ID.

#### Scenario: Allocate a subscriber with Event ID omitted
- **WHEN** the application creates a subscriber on a supplied dialog with Event ID omission requested
- **THEN** the usage SHALL start in NULL with no presence entries
- **AND** a prepared SUBSCRIBE SHALL omit the Event ID.

### Requirement: Presence subscription request preparation

The package SHALL prepare unsent, bodyless SUBSCRIBE requests for initiation, renewal and zero-expiry operations. The requests SHALL advertise PIDF followed by XPIDF, preserve the usage's event identity and include application headers attached to the usage. An explicit expiry SHALL override the requested interval for the operation.

#### Scenario: Prepare a zero-expiry request on an existing usage
- **WHEN** the application prepares a SUBSCRIBE with explicit expiry zero and an attached extra header
- **THEN** the unsent request SHALL carry `Expires: 0`, the existing event identity, both Accept types in package order and the extra header.

### Requirement: Presence default duration

The standards profile SHALL default to 3600 seconds (RFC 3856 §6.4). The package SHALL support configuring 600 seconds as the compatibility default. The selected default SHALL apply to initial subscriber preparation with unspecified expiry and SHALL be the notifier's default and maximum grant.

#### Scenario: Apply configured and standards durations
- **WHEN** the subscriber prepares an initial request without specifying expiry and the notifier separately receives a request with Expires omitted
- **THEN** the subscriber request and notifier grant SHALL use 3600 seconds with standards defaults or 600 seconds with the compatibility default selected.

#### Scenario: Apply the grant ceiling
- **GIVEN** a configured notifier default of 600 seconds
- **WHEN** the notifier accepts requests for 300 seconds and 900 seconds on separate usages
- **THEN** the grants SHALL be 300 and 600 seconds respectively.

### Requirement: Presence notifier creation

The presence notifier creation operation SHALL take a server dialog and its incoming SUBSCRIBE and match the Event package token case-insensitively. A missing Event SHALL return a creation error mapped to 400. A different event token SHALL return a creation error mapped to 489. Creation failure SHALL leave the initial SIP response to the application.

#### Scenario: Compare missing, foreign and mixed-case Event
- **WHEN** the application supplies otherwise admissible requests with no Event, `Event: other` and `Event: PrEsEnCe` separately
- **THEN** the operation SHALL report 400 and 489 for the first two without sending the responses
- **AND** the third request SHALL pass the event check.

#### Scenario: Preserve the accepted subscription event identity
- **GIVEN** initial notifier creation accepted `Event: PrEsEnCe;id=Alpha`
- **WHEN** the notifier prepares and sends a matching NOTIFY
- **THEN** the transmitted Event SHALL preserve the token spelling `PrEsEnCe` and identifier `Alpha`.

### Requirement: Presence initial acceptance

The package SHALL expose initial notifier acceptance as an operation separate from creation and notification submission. The application SHALL control selection and disclosure of presence status in the initial notification. A SUBSCRIBE body SHALL NOT automatically select a presence filter.

#### Scenario: Accept a positive request with a text body
- **WHEN** the application creates a notifier from a well-formed positive presence SUBSCRIBE with a text/plain body and accepts it without yet submitting NOTIFY
- **THEN** the usage SHALL still be in NULL immediately after acceptance
- **AND** the request text SHALL NOT automatically filter the status the application supplies for the initial NOTIFY.

### Requirement: Presence notification media candidates

An absent Accept SHALL select PIDF. For an explicit Accept, PIDF SHALL be eligible through matching concrete or wildcard media ranges. Legacy XPIDF SHALL be eligible when explicitly named by a matching concrete range, including an XPIDF-only offer. Generated presence SUBSCRIBE offers SHALL include PIDF (RFC 3856 §§6.5, 6.7).

#### Scenario: Negotiate omitted, wildcard and legacy offers
- **WHEN** the only offered header is omitted, `Accept: application/*` or `Accept: application/xpidf+xml`, respectively
- **THEN** the selected formats SHALL be PIDF, PIDF and XPIDF, respectively.

### Requirement: Presence media preference weights

For explicit Accept, the package SHALL use SIP's media-range matching and specificity rules, with omitted quality equal to 1 and zero excluding a candidate. It SHALL select the eligible format with highest positive quality. Equally weighted explicitly offered formats SHALL be considered in their offered order (RFC 3261 §20.1).

#### Scenario: Prefer an explicitly weighted legacy format
- **WHEN** a notifier receives `Accept: application/pidf+xml;q=0.4, APPLICATION/XPIDF+XML;q=0.8`
- **THEN** it SHALL select XPIDF.

#### Scenario: Respect a more specific exclusion
- **WHEN** a notifier receives `Accept: application/*;q=1, application/pidf+xml;q=0, application/xpidf+xml;q=0.2`
- **THEN** it SHALL select XPIDF.

#### Scenario: Resolve an equal-weight offer
- **WHEN** a notifier receives `Accept: application/xpidf+xml, application/pidf+xml`
- **THEN** it SHALL select the first offered eligible format, XPIDF.

### Requirement: Incompatible presence media offer

A positive presence SUBSCRIBE with an explicit Accept that allows no available presence representation SHALL fail media admission with 406. For initial creation the application SHALL receive the mapped failure and control the response.

#### Scenario: Reject empty and incompatible offers
- **WHEN** notifier creation is attempted with an explicit empty Accept, a text/plain-only offer or a PIDF-only offer at quality zero
- **THEN** each attempt SHALL return a creation failure mapped to 406 without establishing a usage.

### Requirement: Latest accepted presence media offer

A body in a presence NOTIFY SHALL follow the media choice of the latest accepted SUBSCRIBE, including the confirmation of a successful refresh (RFC 3856 §6.7). A rejected refresh SHALL preserve the previous selection. If an accepted zero-expiry request leaves no acceptable format, its required terminal NOTIFY SHALL be bodyless.

#### Scenario: Change media on refresh
- **GIVEN** an active PIDF usage with presence data
- **WHEN** a positive refresh explicitly offering only XPIDF is accepted
- **THEN** its confirmation and subsequent state-bearing notifications SHALL use XPIDF until another accepted SUBSCRIBE changes the selection.

#### Scenario: Refuse an incompatible refresh
- **GIVEN** a usage that negotiated XPIDF
- **WHEN** a positive refresh offers only text/plain
- **THEN** the refresh SHALL receive 406 and SHALL produce no confirmation for that refresh
- **AND** later state-bearing NOTIFY requests on the usage SHALL still use XPIDF.

#### Scenario: Confirm removal without a mutually acceptable format
- **WHEN** a matching in-dialog SUBSCRIBE with zero expiry and a text/plain-only offer is accepted
- **THEN** the required terminal NOTIFY SHALL contain no body.

### Requirement: Notifier status updates

A notifier SHALL support setting presence status independently for each usage. The setter SHALL retain copies of tuple values needed later, and zero entries SHALL clear the stored tuple set. Setting status SHALL NOT send NOTIFY or change SIP subscription state.

#### Scenario: Clear status without sending
- **GIVEN** two usages that each have a populated tuple set
- **WHEN** the application sets zero entries on the first usage
- **THEN** its tuple set SHALL become empty, the second usage SHALL keep its own status, and neither usage SHALL send a notification or change subscription state due to the setter.

### Requirement: Notifier tuple identity on update

While a notifier status entry remains populated at the same position, updating its availability or contact SHALL preserve its established tuple ID.

#### Scenario: Change availability and contact at an existing position
- **WHEN** the application updates a populated position with a different ID, a new contact and a different basic availability
- **THEN** the next PIDF notification SHALL carry the established ID with the new contact and availability.

### Requirement: Presence NOTIFY body preparation

The notifier SHALL support preparing an unsent NOTIFY for an explicitly selected subscription state or for the current state. With tuples and an acceptable format, preparation SHALL include that format and use the local dialog identity as presentity. An explicit nonterminal NOTIFY requires tuples. An explicit terminal or current-state NOTIFY with no tuples SHALL be preparable without a body.

#### Scenario: Prepare then submit a pending notification
- **GIVEN** the application supplies notifier status and PIDF is selected
- **WHEN** it prepares a pending NOTIFY and subsequently submits it
- **THEN** the prepared request SHALL contain PIDF for the local dialog identity
- **AND** the preparation alone SHALL send nothing.

#### Scenario: Prepare requests without stored tuples
- **WHEN** the application separately requests explicit active, explicit terminal and current-state NOTIFY preparation on an empty usage
- **THEN** the explicit active preparation SHALL fail
- **AND** the explicit terminal and current-state preparations SHALL return bodyless requests.

### Requirement: Default presence subscriber renewal

At the renewal opportunity defined by `sip-event-subscriptions`, the presence subscriber SHALL submit a SUBSCRIBE with the stored interval if no application renewal callback is installed. An installed callback SHALL own renewal submission.

#### Scenario: Renew with the stored interval
- **WHEN** the subscriber reaches renewal without an application renewal callback
- **THEN** it SHALL submit an in-dialog presence SUBSCRIBE with the stored requested duration.

### Requirement: Default presence notifier actions

Without an application refresh callback, the notifier SHALL submit current state on an accepted positive refresh and a terminal NOTIFY with reason `timeout` on in-dialog removal. Without an application server timeout callback, notifier expiry SHALL submit a terminal NOTIFY with reason `timeout`. Each installed callback SHALL take over its corresponding default action.

#### Scenario: Confirm an accepted positive refresh
- **WHEN** the notifier accepts a positive refresh and no application refresh callback is installed
- **THEN** it SHALL submit the current-state confirmation under the generic subscription ordering rules.

#### Scenario: Send the default terminal notification
- **WHEN** the usage expires without an application timeout callback or processes an in-dialog zero-expiry request without an application refresh callback
- **THEN** the notifier SHALL submit a terminal NOTIFY with reason `timeout`.

#### Scenario: Delegate the timeout action
- **WHEN** the usage expires with an application server timeout callback installed
- **THEN** the callback SHALL own submission and the package SHALL NOT also submit its default terminal NOTIFY.

### Requirement: Direct presence notification media

For a NOTIFY matched by the generic subscription framework, the package SHALL recognize `application/pidf+xml` and `application/xpidf+xml` by case-insensitive type and subtype comparison. A charset parameter SHALL NOT prevent dispatch to the presence parser.

#### Scenario: Dispatch a parameterized PIDF body
- **WHEN** a matched NOTIFY carries valid PIDF with `Content-Type: Application/PIDF+XML; charset=UTF-8`
- **THEN** the package SHALL parse the body as a complete PIDF status candidate.

### Requirement: Presence multipart selection

In a recognized multipart NOTIFY body, the package SHALL select the first immediate PIDF part in wire order, or the first immediate XPIDF part if there is no PIDF part. A selected part that fails presence parsing SHALL yield a content failure.

#### Scenario: Prefer PIDF over an earlier XPIDF part
- **WHEN** a multipart/mixed NOTIFY contains XPIDF followed by two valid PIDF parts with distinct tuple IDs
- **THEN** the first PIDF part SHALL supply the complete candidate.

#### Scenario: Reject a malformed preferred part
- **WHEN** a multipart/mixed NOTIFY contains invalid PIDF and valid XPIDF
- **THEN** the selected PIDF SHALL yield a content failure without applying the XPIDF.

### Requirement: Unusable notification content

An unsupported body, multipart without a supported part, or presence parse failure SHALL produce no candidate and leave committed presence unchanged. By default the package SHALL return 488 with Accept listing both presence formats and a Warning diagnostic, without invoking the receive callback. The package SHALL support a configured 200 policy for application-handled content.

#### Scenario: Refuse each unusable content form
- **GIVEN** a usage with committed presence and default bad-content policy
- **WHEN** it separately receives text/plain, multipart with only a text/plain part, and malformed PIDF
- **THEN** each SHALL yield 488 with both presence types in Accept and a Warning
- **AND** the receive callback SHALL be skipped and committed presence SHALL be preserved.

#### Scenario: Permit application-managed content
- **WHEN** a usage configured for successful handling of unusable content receives an unsupported body
- **THEN** the package SHALL allow the success response policy without supplying a new presence candidate or replacing committed presence.

### Requirement: Candidate presence visibility

When a matched NOTIFY yields valid presence content, the package SHALL parse it before the application receive callback. Inside that callback the presence getter SHALL expose the candidate while SIP subscription state still reports its prior value.

#### Scenario: Inspect a candidate before responding
- **GIVEN** a pending usage with committed tuple A
- **WHEN** the receive callback handles an active NOTIFY containing tuple B
- **THEN** it SHALL see tuple B and the pending SIP subscription state.

### Requirement: Commit full presence on acceptance

A 2xx decision on a valid full presence NOTIFY SHALL commit its candidate as a complete replacement before any resulting state callback, including when there is no application receive callback. A non-2xx decision SHALL discard the candidate. A valid zero-tuple PIDF body SHALL replace the prior full presence and clear its typed tuple projection.

#### Scenario: Accept and replace full status
- **GIVEN** a pending usage with two committed tuples
- **WHEN** it accepts an active NOTIFY whose full document contains only a different tuple
- **THEN** the resulting state callback and subsequent getters SHALL expose only the new tuple.

#### Scenario: Reject or clear a tuple set
- **GIVEN** a usage with committed tuples
- **WHEN** a valid different candidate is rejected
- **THEN** the subsequent getter SHALL still expose the previous tuples
- **AND** a later accepted PIDF document containing zero tuples SHALL clear them, even without a receive callback installed.

### Requirement: Bodyless notification retains full presence

A bodyless matched presence NOTIFY SHALL reach the receive callback if installed. Acceptance SHALL leave the last full document current while allowing the generic subscription state to change (RFC 3856 §§6.7–6.10). The typed view during processing and after acceptance SHALL retain prior tuple values and expose no PIDF tuple handles for the bodyless message.

#### Scenario: Receive a bodyless terminal notification
- **GIVEN** a usage with a previously accepted full PIDF document
- **WHEN** the receive callback handles and accepts a bodyless terminal NOTIFY
- **THEN** the callback SHALL see the prior tuple values without message-specific PIDF tuple handles
- **AND** termination SHALL follow the subscription framework without applying a new presence document.

### Requirement: Presence snapshot lifetime

Borrowed snapshot fields and received PIDF node handles SHALL be readable during the callback in which they are exposed. A rejected candidate MAY expire after its receive callback returns. Committed storage MAY expire on replacement or teardown, including terminal processing on a retained usage. An application copy made while the values are readable SHALL remain independent.

#### Scenario: Preserve a value from a rejected candidate
- **WHEN** the application copies a borrowed tuple ID during a receive callback and rejects the candidate
- **THEN** the application copy SHALL remain usable after the callback returns.

### Requirement: PIDF root and namespaces

PIDF SHALL use `application/pidf+xml` and a `presence` root in `urn:ietf:params:xml:ns:pidf` with an `entity` presentity URI. Recognition SHALL use namespace URI and case-sensitive local name, independent of prefix spelling. PIDF output SHALL support UTF-8 and carry the XML declaration (RFC 3863 §§4.1–4.2, 4.4, 5.2; RFC 4479 §3.1).

#### Scenario: Parse equivalent namespace bindings
- **WHEN** a caller supplies equivalent PIDF documents using default and explicit prefixes for the registered namespace
- **THEN** both SHALL yield the same presentity and typed tuple data.

#### Scenario: Reject an unrelated root namespace
- **WHEN** the presence decoder is given a `presence` root bound to a different namespace, including the registered URI with an extra trailing colon
- **THEN** it SHALL return a PIDF parse error.

### Requirement: PIDF wire element order

Produced PIDF SHALL order root children as tuples, PIDF notes, then foreign extensions. A tuple SHALL have a unique XML ID and leading status with at least one value, followed by foreign extensions, optional contact, notes and optional timestamp. A basic status, when included, SHALL precede other status children and carry `open` or `closed` (RFC 3863 §§4.1.2–4.1.7, 4.4).

#### Scenario: Serialize a tuple with a note and timestamp
- **WHEN** the package emits a PIDF document containing a tuple with a contact, a note and an automatic timestamp, a root note and an RPID person
- **THEN** the tuple SHALL precede the root note and the root note SHALL precede the person
- **AND** the tuple's status, contact, note and timestamp SHALL appear in that order.

#### Scenario: Serialize a tuple with extension-only status
- **WHEN** a caller supplies a tuple whose status consists solely of a valid extension value
- **THEN** the emitted status SHALL contain that qualified extension value without requiring a basic element.

### Requirement: PIDF contact, note and timestamp semantics

PIDF contact SHALL represent a communication URI. A supplied wire contact priority SHALL be decimal from 0 to 1 inclusive with at most three fractional digits. PIDF notes SHALL describe their enclosing presentity or tuple and MAY carry `xml:lang`. A wire tuple timestamp SHALL be RFC 3339 status-change time, using uppercase T and Z when those characters apply (RFC 3863 §§4.1.5–4.1.7).

#### Scenario: Inspect optional wire metadata
- **WHEN** a valid document supplies distinct root and tuple notes, a contact with priority `0.125` and a timestamp of `2026-01-02T03:04:05.250+02:00`
- **THEN** the document view SHALL keep the notes at their respective levels and expose the priority and timestamp with their original text.

### Requirement: PIDF raw tuple operations

The PIDF document API SHALL allow creating a document with no tuples, adding a tuple with a supplied ID and an initially closed basic status, enumerating tuples in document order, finding by ID, changing the ID and removing tuples.

#### Scenario: Edit tuple identity and membership
- **GIVEN** a new PIDF document with no tuples
- **WHEN** the caller adds tuples A and B, renames B to C and removes A
- **THEN** only C SHALL remain in traversal and be findable by its current ID
- **AND** its initial basic status SHALL be closed.

### Requirement: PIDF raw field operations

The PIDF document API SHALL allow reading and changing tuple basic status and the lexical text of contact, priority and timestamp. It SHALL allow adding and traversing notes independently at root and tuple level. Optional string accessors SHALL expose absence as empty, and the XML view SHALL expose available extension elements and note attributes.

#### Scenario: Read and update optional tuple fields
- **GIVEN** a new tuple without contact, priority or timestamp
- **WHEN** the caller reads the optional values, then supplies a contact, priority and timestamp
- **THEN** the original values SHALL be empty and subsequent reads SHALL expose the supplied values.

### Requirement: Standalone presence XML operations

Standalone PIDF and XPIDF parse and serialization SHALL follow the counted lexical XML contract in `xml-utilities`. A parsed raw document SHALL borrow input bytes while both its input and caller context remain live. Serialization with sufficient capacity SHALL return the byte count without changing the byte immediately following the output.

#### Scenario: Preserve XML reference spelling in a raw document
- **WHEN** a raw PIDF document with a counted, zero-terminated input contains `&amp;` in a note and is serialized to a sufficiently large buffer
- **THEN** the emitted note SHALL retain that reference spelling
- **AND** the byte at the returned count SHALL remain unchanged.

### Requirement: Presence document copying and borrowed timestamp

Document constructors and copying field setters SHALL retain supplied values independently of source strings. When the caller explicitly chooses the non-copying timestamp operation on an existing PIDF timestamp, timestamp text SHALL reference the supplied backing bytes while those bytes remain available.

#### Scenario: Compare timestamp ownership
- **GIVEN** tuples with existing timestamps and live mutable input text
- **WHEN** the caller sets one timestamp using copying mode, the other using non-copying mode and changes the source text in place
- **THEN** the first timestamp SHALL retain its prior text and the second SHALL reflect the change.

### Requirement: Full PIDF from typed status

The PIDF body operation SHALL synchronously produce a full document for the supplied presentity and emit one tuple per supplied entry in input order. It SHALL preserve supplied valid IDs, supply nonempty unique XML IDs for entries missing an ID, emit the entry's basic status, and include contact when supplied. Zero entries SHALL produce a valid zero-tuple document.

#### Scenario: Build full documents with populated and empty status
- **WHEN** the caller builds PIDF from an open entry with a supplied ID and contact followed by a closed entry lacking both, and then separately builds PIDF from zero entries
- **THEN** the first document SHALL retain the first entry's values and include an independently identifiable closed second tuple without contact
- **AND** the second document SHALL have a valid presence root and no tuples.

### Requirement: PIDF typed tuple projection

A valid PIDF document SHALL project its first eight tuples in document order, with ID, basic open flag, contact and the corresponding PIDF tuple view. An absent contact SHALL project as empty. A status with only extension values SHALL project a false basic-open flag, while the tuple view retains its actual status elements. Raw tuple traversal SHALL expose all tuples.

#### Scenario: Project an extension-only tuple and a surplus tuple
- **WHEN** a valid nine-tuple PIDF document has an extension-only status and no contact on its first tuple
- **THEN** typed decoding SHALL return the first eight entries, with a false basic-open flag and empty contact on the first
- **AND** raw traversal SHALL expose all nine tuples and the first tuple's extension status.

### Requirement: Standalone presence decoding result ownership

Standalone typed presence decoding SHALL complete synchronously. Its ID and contact values, and any returned PIDF tuple subtree, SHALL remain stable in the result context independently of subsequent edits to the live input bytes.

#### Scenario: Change input after standalone status decoding
- **WHEN** the caller decodes a PIDF document and edits the original input bytes for a tuple's ID and contact
- **THEN** the result values and returned tuple subtree SHALL still contain the original data.

### Requirement: PIDF parse failure

The standalone PIDF body decoder SHALL return a PIDF-specific parse error and no document or typed candidate for zero-byte input, an unclosed XML root or a root other than PIDF presence.

#### Scenario: Distinguish invalid and empty presence documents
- **WHEN** the decoder is given zero bytes, an unclosed presence root and a valid PIDF presence with no tuples in separate operations
- **THEN** the first two SHALL fail with the PIDF error and the last SHALL succeed with an empty typed tuple set.

### Requirement: XPIDF document profile

The legacy `application/xpidf+xml` document SHALL contain `presence`, a direct `presentity` with `uri`, and an `atom` with `atomid` enclosing an `address` with `uri` and a `status` with a `status` attribute. Creating a document from a SIP URI SHALL use that URI as the address, append `;method=SUBSCRIBE` for the presentity URI, generate an atom ID and start open. This profile follows the expired draft-rosenberg-impp-pidf-00 §§4, 4.1, 8.

#### Scenario: Construct a legacy document from a SIP URI
- **WHEN** the caller creates an XPIDF document for `sip:alice@example.test`
- **THEN** the presentity URI SHALL be `sip:alice@example.test;method=SUBSCRIBE`, the address URI SHALL be `sip:alice@example.test`, and the atom SHALL have a generated ID and open status.

### Requirement: XPIDF document editing

The XPIDF document API SHALL allow setting the presentity and address URIs together to the supplied value and setting the basic status to open or closed independently.

#### Scenario: Update URI and close a constructed document
- **WHEN** the caller sets a new URI and sets status closed
- **THEN** both URI fields SHALL contain the new value and the address status SHALL be closed.

### Requirement: XPIDF body generation from typed status

The XPIDF body operation SHALL use the supplied presentity URI to construct one atom and one address. The first status entry SHALL determine availability, and empty input SHALL produce closed status. Entry IDs, contact values and RPID fields SHALL NOT supply XPIDF fields. This profile SHALL omit PIDF timestamps.

#### Scenario: Generate one record from several entries
- **WHEN** the first status entry is closed and another is open, both with contacts different from the supplied entity
- **THEN** the output SHALL carry a single closed record whose address derives from the entity and whose atom has a generated ID.

### Requirement: XPIDF typed projection

A supported XPIDF document SHALL project one typed entry from the first atom and its first address. The projection SHALL use the presentity URI as contact and expose an empty tuple ID and no PIDF tuple handle. Open SHALL project true, while closed and historical inuse SHALL project false.

#### Scenario: Prefer the first atom and address
- **WHEN** the first address of the first atom uses inuse and later addresses and atoms carry open
- **THEN** the result SHALL contain one false basic-open entry with the presentity URI as contact, an empty ID and no PIDF tuple handle.

### Requirement: XPIDF parse errors

The XPIDF decoder SHALL return an XPIDF-specific parse error and no document or typed candidate for empty or malformed XML, an unrelated root, or a missing required presentity URI, atom ID, address URI or status value in the supported record. A supplied atom ID MAY use `atomid` or the legacy spelling `id`.

#### Scenario: Distinguish alternate ID spelling from a missing field
- **WHEN** one valid record uses `id` on its atom and a second otherwise identical record omits the atom identifier
- **THEN** the first SHALL decode and the second SHALL return the XPIDF parse error.

### Requirement: RPID typed person vocabulary

The PIDF rich projection SHALL support a person with optional caller ID, one value of Unknown, Away or Busy, and an optional note. The encoded person SHALL be a direct child in `urn:ietf:params:xml:ns:pidf:data-model` with an ID. Its `activities` and typed activity elements SHALL use `urn:ietf:params:xml:ns:pidf:rpid`. The basic availability of tuples SHALL remain independent (RFC 4479 §5.1.2; RFC 4480 §§3.1–3.2, 5).

#### Scenario: Encode a busy person alongside an open tuple
- **WHEN** the caller builds PIDF with an open tuple and a rich record with ID P and Busy
- **THEN** it SHALL contain an open tuple and a separate data-model person with ID P and an RPID busy activity.

### Requirement: RPID person creation from optional values

A supplied occurrence ID SHALL be preserved. Away or Busy without an ID SHALL generate a nonempty occurrence ID. An explicit ID with Unknown SHALL generate an explicit unknown activity. A note-only rich record SHALL generate a PIDF compatibility note without a person, and an entirely empty record SHALL add no rich content.

#### Scenario: Build omitted and explicit occurrence IDs
- **WHEN** the caller separately adds Away without an ID, Unknown with ID P, and a note-only record
- **THEN** the first SHALL contain a generated person ID, the second SHALL contain person P with unknown activity, and the third SHALL contain the compatibility note without a person.

### Requirement: Repeated raw person additions

The direct PIDF document operation SHALL allow appending multiple person occurrences with distinct IDs in submission order, after the root's PIDF notes.

#### Scenario: Append two independently identifiable occurrences
- **WHEN** the caller directly adds two populated rich records with distinct IDs to one PIDF document
- **THEN** raw document traversal SHALL expose both person occurrences in the order submitted.

### Requirement: RPID notes in generated PIDF

When a person is written with a descriptive note, the package SHALL write the note in the data-model person. A supplied note SHALL also fill a missing PIDF compatibility note on the first tuple or, with no tuples, at the root. The package SHALL preserve an existing note at the selected compatibility location.

#### Scenario: Add a person without replacing a tuple note
- **GIVEN** a PIDF document whose first tuple already has a note
- **WHEN** the caller adds a person with a different note
- **THEN** the person SHALL have its own note and the existing tuple note SHALL remain unchanged.

### Requirement: Typed presence note text

Typed note creation SHALL encode the application value as XML character data with the required escaping. Typed rich extraction SHALL return the note's character value. The raw XML document view SHALL preserve lexical XML reference spellings under `xml-utilities`.

#### Scenario: Round trip a note containing markup-significant text
- **WHEN** a typed rich note has the value `Away & <unavailable>` and the resulting PIDF is decoded
- **THEN** the encoded note SHALL be well-formed XML, the raw representation SHALL expose escaped markup, and the typed result SHALL contain `Away & <unavailable>`.

### Requirement: Direct RPID extraction

The direct extractor SHALL select the first qualified data-model person, the first qualified RPID activities block in that person and its first activity element. Namespace bindings SHALL govern recognition independently of prefix spelling. Missing activity, explicit unknown, an unrepresentable first activity and a foreign activity element SHALL project Unknown. The projection SHALL NOT evaluate activity time windows.

#### Scenario: Extract a prefixed person with competing activities
- **WHEN** a valid prefixed document has two persons and the first person's first activities block contains `away` followed by `busy`
- **THEN** direct extraction SHALL return the first person and Away, independent of the prefixes used.

#### Scenario: Leave unrepresentable activity as Unknown
- **WHEN** the first activity is RPID meeting or a foreign element named away, followed by a recognized RPID busy
- **THEN** the scalar projection SHALL be Unknown.

### Requirement: Direct rich note precedence

For the single typed rich view, direct extraction SHALL prefer the first recognized activity note, then the first person note, the first note on the first tuple, then the first root PIDF note, using document order within a level. The scalar projection SHALL expose no language tag. Direct extraction SHALL support a person without tuples and a compatibility note without a person, and report absence when neither is available.

#### Scenario: Keep one localized note according to precedence
- **WHEN** a document contains an activity note, two localized person notes, a first-tuple note and a root note
- **THEN** direct extraction SHALL expose the activity note
- **AND** without the activity note it SHALL expose the first person note in document order.

#### Scenario: Extract a root note without a person or tuple
- **WHEN** a PIDF document contains only a root note
- **THEN** direct rich extraction SHALL expose that note and typed PIDF decoding SHALL return zero tuples.

### Requirement: RPID projection on typed tuple status

The typed PIDF body operation SHALL use rich information from the first status entry only. PIDF decoding SHALL expose the direct rich result on the first returned tuple entry only. A document with rich information and no tuples SHALL yield a successful empty typed status.

#### Scenario: Project one document-level person into ordered tuples
- **WHEN** typed values for two entries with different activities are used to build and decode a PIDF body
- **THEN** the document SHALL carry the first entry's rich information and the resulting typed status SHALL attach it only to the first tuple entry.

### Requirement: Raw rich metadata access

The raw PIDF document view SHALL retain available activity validity attributes, person timestamps and foreign rich-presence elements as XML. The typed rich record SHALL expose only its supported person ID, activity and note fields.

#### Scenario: Inspect metadata alongside the scalar result
- **WHEN** the caller parses PIDF with a person timestamp and a time-qualified activities block
- **THEN** the raw view SHALL expose both metadata forms while the typed view SHALL expose the applicable scalar fields only.

### Requirement: Independent rich records

Copying a typed rich record or extracting it into a separate live destination SHALL preserve its ID, activity and note independently of later edits to source storage or release of the source document.

#### Scenario: Read copied rich values after source release
- **WHEN** a caller extracts a rich record into a separate live destination and releases the source document
- **THEN** the extracted values SHALL remain readable in that destination.

### Requirement: Automatic PIDF tuple timestamps

Automatic timestamps SHALL be enabled by default for typed PIDF body generation. With the setting enabled, each emitted tuple SHALL carry RFC 3339 UTC time sampled for the current body generation. With the setting disabled, the generator SHALL omit automatic timestamps. The setting SHALL leave explicit timestamp operations and incoming timestamp inspection available.

#### Scenario: Rebuild with timestamp generation enabled
- **WHEN** the caller builds PIDF from the same two typed entries at two known generation times sufficiently far apart to be distinguishable at the emitted precision
- **THEN** each generated tuple SHALL carry a UTC timestamp reflecting its own generation time.

#### Scenario: Opt out of automatic timestamps
- **WHEN** the caller builds PIDF with automatic timestamps disabled
- **THEN** generated tuples SHALL have no automatic timestamp and the caller SHALL still be able to set a timestamp through the raw document API.

### Requirement: Full PIDF publication content

The PIDF body operation SHALL be available without a presence subscription and SHALL synchronously return `application/pidf+xml` using the supplied presentity and status. The application SHALL be able to attach that full body to a prepared presence PUBLISH under `sip-event-publication`. A refresh or removal SHALL carry no presence body (RFC 3903 §§4.2–4.5, 10.1–10.5).

#### Scenario: Publish and then send bodyless operations
- **WHEN** a caller sends an initial presence PUBLISH with full generated PIDF, then sends a bodyless refresh and removal using the valid tag returned by each preceding success
- **THEN** the compositor SHALL receive `Event: presence` and the supplied PIDF state in the initial request
- **AND** the refresh and removal SHALL carry no PIDF body.

### Requirement: Tuple identity in a full publication replacement

Within one conditional presence publication, full replacement content SHALL keep the ID of each retained tuple, omit IDs of removed tuples and use new IDs for added tuples (RFC 3903 §§10.1–10.5). The body builder SHALL preserve caller-supplied IDs so the application can carry identity across requests.

#### Scenario: Replace selected tuples in one publication
- **GIVEN** a successful initial presence publication with tuples A and B and a usable entity tag
- **WHEN** the caller sends a conditional modification using that tag and full PIDF containing retained tuple A with changed availability and new tuple C
- **THEN** the compositor SHALL receive `Event: presence`, `Content-Type: application/pidf+xml` and a full body with the same presentity, ID A with the updated status and ID C, with B absent.
