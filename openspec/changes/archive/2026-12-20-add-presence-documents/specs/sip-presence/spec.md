## Purpose

Define the package-specific SIP presence documents, owned typed projections and publication body profiles.

## ADDED Requirements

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
