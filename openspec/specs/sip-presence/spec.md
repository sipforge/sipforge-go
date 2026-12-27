# sip-presence Specification

## Purpose
Define the package-specific SIP presence documents, owned typed projections and publication body profiles.

## Requirements

### Requirement: Parse and write namespace-aware PIDF

PIDF SHALL use the presence root in urn:ietf:params:xml:ns:pidf with a presentity URI and application/pidf+xml media type. Parsing SHALL use namespace URIs and case-sensitive local names. Raw parsing SHALL borrow exact-length input and preserve lexical field spellings and foreign elements. Counted output SHALL include a UTF-8 declaration. Invalid input SHALL return a PIDF error without a document or projection.

#### Scenario: Compare equivalent bindings and invalid roots

- **WHEN** a caller supplies equivalent PIDF with default and explicit namespace bindings
- **THEN** both SHALL expose the same presentity and typed tuples
- **AND** an unrelated namespace, unmatched end tag or absent document SHALL yield a PIDF error

#### Scenario: Serialize a borrowed lexical document

- **WHEN** a PIDF note contains an XML reference and the caller supplies an exact-length source and a bounded destination
- **THEN** output SHALL preserve the reference and the destination byte following the returned count

### Requirement: Edit a PIDF document and preserve wire order

A raw document SHALL support zero tuples, ordered tuple insertion and removal, unique XML IDs, basic status and independent root and tuple notes. PIDF output SHALL order tuples before root notes and foreign extensions. A tuple SHALL start with a nonempty status, followed by foreign extensions, optional contact, notes and optional timestamp. A basic state, when present, SHALL precede other status values.

#### Scenario: Edit exact tuple identities and fields

- **WHEN** a caller creates tuples A and B, renames B to C and removes A
- **THEN** traversal and lookup SHALL expose only C with its initial closed basic state
- **AND** the caller SHALL be able to add contact, notes and a timestamp in the required wire order

#### Scenario: Preserve foreign status and note attributes

- **WHEN** a tuple uses a valid qualified extension as its only status value
- **THEN** its full raw status SHALL retain that extension
- **AND** available raw note attributes including xml:lang SHALL remain inspectable

### Requirement: Preserve optional PIDF metadata and its storage contract

Contact SHALL represent a communication URI. A supplied priority SHALL use zero to one inclusive with at most three fractional digits. PIDF timestamp output SHALL use RFC 3339 with uppercase T and Z where applicable. Optional absent raw fields SHALL expose empty values. Copying operations SHALL own their storage. An explicitly borrowed timestamp replacement SHALL retain its supplied counted backing bytes.

#### Scenario: Read metadata at its own level and retain timestamps

- **WHEN** the caller reads tuple and root notes and copies one timestamp while borrowing another
- **THEN** the notes and their attributes SHALL remain at their own levels
- **AND** changes to the supplied timestamp bytes SHALL affect the borrowed timestamp only

### Requirement: Generate full PIDF and decode an owned tuple projection

Typed generation SHALL emit all supplied entries in order as a full document, including zero entries, and preserve supplied valid IDs. Missing IDs SHALL receive fresh unique XML IDs. Generated timestamps SHALL be enabled by default and use the generation time in UTC. The caller SHALL be able to omit them. Typed decoding SHALL return the first eight tuples with owned ID, contact and tuple views, and report a false open flag for extension-only status.

#### Scenario: Generate full status and inspect a bounded projection

- **WHEN** a caller supplies valid open and closed entries and later decodes a document containing nine tuples
- **THEN** generation SHALL preserve supplied IDs and allocate missing IDs
- **AND** typed decoding SHALL return the first eight independently of later edits to its input
- **AND** all nine tuples SHALL remain accessible in the raw document

#### Scenario: Sample generation time with optional omission

- **WHEN** the body builder runs at two distinct generation times and once with automatic timestamps disabled
- **THEN** UTC timestamps SHALL reflect the respective generation times
- **AND** the opt-out body SHALL omit automatic timestamps

### Requirement: Carry full PIDF in presence publication

The PIDF SIP body SHALL be available without a subscription and attach to an initial or modifying presence PUBLISH. A full conditional replacement SHALL preserve supplied retained tuple IDs and reflect removed or added entries. Refresh and removal SHALL remain bodyless under the publication contract.

#### Scenario: Publish, replace, refresh and remove presence state

- **WHEN** a caller publishes A and B, then replaces them with changed A and new C
- **THEN** the peer SHALL receive full PIDF bodies and the replacement SHALL retain A and omit B
- **AND** following refresh and removal SHALL use the current condition without a PIDF body

### Requirement: Offer the separate XPIDF compatibility document

XPIDF SHALL use application/xpidf+xml and counted lexical XML. Construction from a SIP URI SHALL create the presentity URI with the SUBSCRIBE method parameter, one atom with a generated ID and one open address with the supplied URI. Editing SHALL set both URIs to the new value and allow an independent open or closed status.

#### Scenario: Construct and edit a legacy document

- **WHEN** a caller constructs XPIDF from a SIP address and later changes the URI and closes the status
- **THEN** the initial presentity SHALL include the SUBSCRIBE method parameter
- **AND** the edited presentity and address SHALL hold the new value and report closed

### Requirement: Project and generate one XPIDF record

XPIDF body generation SHALL take availability from the first tuple or use closed for empty input. It SHALL derive URI fields from the supplied entity. Typed decoding SHALL own the document, choose the first atom and its first address, use the presentity URI as contact and return no PIDF tuple view. The open value SHALL project true and closed and inuse SHALL project false.

#### Scenario: Prefer the first XPIDF record

- **WHEN** the first supported address is inuse and later addresses or atoms are open
- **THEN** typed decoding SHALL return one closed entry with the presentity URI, an empty ID and no PIDF tuple view

#### Scenario: Generate from typed status with unrelated contacts

- **WHEN** a caller supplies a closed first tuple followed by an open tuple
- **THEN** the generator SHALL produce a single closed record using the supplied entity URI

### Requirement: Reject missing fields in the supported XPIDF record

XPIDF decoding SHALL return its own error and no result for empty or malformed XML, an unrelated root, or missing URI, atom identifier or status of the supported record. Interpret both atomid and id as the atom identifier.

#### Scenario: Compare a legacy alias with an absent atom ID

- **WHEN** one valid atom uses id and an otherwise equivalent atom has no identifier
- **THEN** the alias SHALL be accepted and the absent identifier SHALL produce the XPIDF error

### Requirement: Append independent rich presence occurrences

PIDF SHALL support direct data-model persons with Unknown, Away or Busy activities in the RPID namespace. It SHALL preserve a supplied ID and generate an ID for Away or Busy without one. A nonempty ID with Unknown SHALL emit an explicit unknown activity. A note alone SHALL fill a compatibility note. Multiple occurrences SHALL retain their order after root notes and keep distinct IDs.

#### Scenario: Add explicit and generated persons

- **WHEN** a caller appends a known activity without an ID, an explicit person with Unknown and a note-only record
- **THEN** the first person SHALL have a generated ID and the second SHALL have the supplied ID and unknown value
- **AND** the note-only record SHALL supply a compatibility note without another person

### Requirement: Preserve and select rich notes by their scope

A descriptive rich note SHALL be escaped as XML character data and written in its person. It SHALL fill a missing compatibility note on the first tuple or on the root when no tuples exist. Direct extraction SHALL select the first activity note, person note, note on the first tuple or root note in that precedence, and return owned scalar character values.

#### Scenario: Keep stored compatibility text and extract the preferred note

- **WHEN** a caller adds a rich note containing markup-significant characters to a document with a first-tuple note
- **THEN** the existing note SHALL remain in the tuple and the person note SHALL be escaped on the wire
- **AND** an activity note on the first activities block SHALL take precedence in typed extraction

### Requirement: Project the first qualified rich activity

Direct extraction SHALL select the first qualified person, its first qualified activities block and the first activity. Missing, foreign or unrepresentable activities SHALL project Unknown. Typed projection SHALL leave activity times and unsupported elements in the raw XML. A qualified person or compatible note SHALL suffice for an available direct result.

#### Scenario: Ignore a later supported activity

- **WHEN** the first activity is foreign or unrepresentable and a later activity is Busy
- **THEN** the typed activity SHALL be Unknown and the available raw metadata SHALL remain accessible

### Requirement: Associate document rich state with the first typed tuple

Typed PIDF generation SHALL use only the first entry's rich record and preserve independent tuple availability. Typed decoding SHALL attach direct rich state to the first returned tuple only. A document with rich information and no tuples SHALL yield a successful empty typed tuple set.

#### Scenario: Use the first tuple's rich state

- **WHEN** two entries specify distinct rich records and then return through typed decoding
- **THEN** the document SHALL carry the first entry's rich state and project it only on the first decoded tuple

### Requirement: Register and prepare presence SIP subscriptions

The package SHALL register the canonical presence event with PIDF followed by XPIDF. Creation SHALL leave a new subscriber in NULL without committed presence and allow omission of the generic Event ID. Prepared SUBSCRIBE SHALL be bodyless, preserve the usage identity and headers, and use the explicit expiry or stored duration. The duration defaults to 3600 seconds, with a 600-second compatibility choice. The selected default SHALL also cap notifier grants.

#### Scenario: Prepare initial and removal requests

- **WHEN** a caller prepares a presence SUBSCRIBE with the Event ID omitted and later prepares explicit expiry zero
- **THEN** the requests SHALL advertise PIDF followed by XPIDF and include the usage's configured headers
- **AND** preparation SHALL leave the requests unsent

### Requirement: Admit presence notifiers with applicable media

Notifier creation SHALL preserve the accepted Event spelling and identifier. It SHALL report missing or invalid Event as 400 and a different event as 489. For unavailable representation on a positive SUBSCRIBE it SHALL report 406. The caller SHALL own the initial response and presence disclosure. A SUBSCRIBE body SHALL carry no implicit presence filter.

#### Scenario: Accept mixed-case Event and select a representation

- **WHEN** initial presence requests omit Accept, offer application/* or offer only XPIDF
- **THEN** their media choices SHALL be PIDF, PIDF and XPIDF respectively
- **AND** acceptance SHALL remain separate from the first notification

### Requirement: Match and replace the accepted presence media choice

An explicit Accept SHALL select the highest positive quality after applying range specificity. PIDF SHALL match applicable wildcards, while XPIDF SHALL require a concrete range. Equal explicit weights SHALL use offer order. The latest accepted refresh SHALL set the format for its confirmation and following state notifications. A rejected positive refresh SHALL preserve the current format. Accepted expiry zero with no representation SHALL use a bodyless terminal notification.

#### Scenario: Apply a weighted or revised offer

- **WHEN** an active PIDF usage accepts a refresh with only XPIDF and later refuses a positive refresh with no presence format
- **THEN** its confirmation and subsequent bodies SHALL use XPIDF
- **AND** the refused refresh SHALL receive 406 and SHALL produce no confirmation

### Requirement: Prepare notifier status independently of sending

The notifier SHALL copy application status and preserve each established tuple ID while its position remains populated. Clearing status SHALL leave SIP state and transmission unchanged. A prepared state-bearing NOTIFY SHALL use the local dialog identity and selected format. An explicit nonterminal preparation SHALL require tuples. Current and terminal preparation SHALL support an empty body.

#### Scenario: Update an established position and prepare a NOTIFY

- **WHEN** a caller supplies a new contact and different ID at a populated position
- **THEN** the unsent PIDF draft SHALL preserve that position's established ID and use the new contact

### Requirement: Apply presence renewal and notification defaults

The subscriber SHALL renew with the stored duration when its renewal callback is absent. The notifier SHALL confirm a positive accepted refresh with current state. Removal and server expiry SHALL cause a terminal NOTIFY with reason timeout under the default policy. An installed callback SHALL own its corresponding submission.

#### Scenario: Confirm an accepted refresh or release callback ownership

- **WHEN** one notifier has no refresh callback and a second has an application refresh callback
- **THEN** the first SHALL send the ordered confirmation and the second SHALL let its callback provide the required notification

### Requirement: Select and validate complete presence notification content

The subscriber SHALL accept PIDF and XPIDF by case-insensitive media type and subtype. In multipart it SHALL choose the first immediate PIDF part or the first immediate XPIDF part if there is no PIDF. An unsupported or unparseable selection SHALL preserve committed status. The default response SHALL be 488 with Accept and Warning. An explicit successful policy SHALL permit application handling without a replacement candidate.

#### Scenario: Select a malformed preferred multipart part

- **WHEN** XPIDF accompanies a malformed preferred PIDF in a multipart NOTIFY
- **THEN** the PIDF parse failure SHALL cause the configured bad-content outcome and SHALL preserve the committed document

### Requirement: Publish accepted presence snapshots in notification order

The subscriber SHALL expose a parsed candidate during the receive callback with the prior SIP state. A successful response SHALL commit the complete candidate before publishing resulting state. A rejection SHALL preserve committed presence. A successful empty PIDF SHALL clear previous tuples. A bodyless NOTIFY SHALL retain the full document and expose prior typed values without tuple handles. Owned copies SHALL survive callback return and teardown.

#### Scenario: Reject and replace complete presence state

- **WHEN** a callback rejects a candidate with new tuples and later accepts a document containing zero tuples
- **THEN** the first result SHALL preserve the old document and the second SHALL clear the typed status before its state callback

#### Scenario: Accept bodyless termination

- **WHEN** a usage accepts a bodyless terminal NOTIFY
- **THEN** it SHALL keep the previous full presence and expose its scalar entries without PIDF tuple handles
