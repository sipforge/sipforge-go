## ADDED Requirements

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
