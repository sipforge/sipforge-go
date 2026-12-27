# sip-message-composition Specification

## Purpose
Define independently owned RFC 3994 composition XML and typed SIP bodies, including bounded rendering and synchronous parsing.

## Requirements

### Requirement: Render equivalent composition XML and SIP bodies

Standalone XML and typed bodies SHALL serialize the same indication as UTF-8 XML 1.0. The body SHALL identify application/im-iscomposing+xml. The root SHALL be isComposing in the registered namespace. Standard children SHALL use that namespace and occur in the order state, lastactive, contenttype, refresh.

#### Scenario: Serialize the indication

- **WHEN** a caller constructs a body and standalone XML for an active indication with all optional values
- **THEN** both SHALL express the same state and optional values in the required order

### Requirement: Preserve composition text and optional values

Construction SHALL use active or idle state and include optional lastactive and contenttype when supplied. XML escaping SHALL preserve supplied legal character data. Active indications SHALL include a supplied positive refresh. Idle and absent refresh SHALL omit the refresh element.

#### Scenario: Escape a media hint and omit an idle refresh

- **WHEN** a caller builds an idle indication with an ampersand in its hint and a supplied positive refresh
- **THEN** the parsed hint SHALL include the original ampersand and there SHALL be no refresh

### Requirement: Parse exactly the supplied span and qualified fields

Parsing SHALL read only the supplied bytes and leave them unchanged. It SHALL match standard fields by exact local name and namespace URI. An unknown present state token SHALL represent idle. Optional fields SHALL distinguish absent values and a present empty media hint. XML Schema dateTime SHALL retain its decoded lexical offset. A received positive refresh SHALL be available even when idle.

#### Scenario: Parse equivalent namespace bindings and optional values

- **WHEN** a prefixed idle indication has a +02:00 lastactive time, an empty contenttype and a positive refresh
- **THEN** parsing SHALL retain the offset and expose both present options

### Requirement: Distinguish invalid XML from invalid composition data

Malformed or empty XML SHALL return an XML syntax error. A well-formed wrong root, missing or repeated direct state, misplaced standard field or invalid lastactive or refresh SHALL return a composition error. Foreign-namespace extensions after standard fields SHALL be acceptable and SHALL leave projected fields unchanged.

#### Scenario: Ignore a foreign element with a standard local name

- **WHEN** a foreign state element follows a valid qualified active state
- **THEN** the document SHALL stay active

#### Scenario: Reject invalid standard values

- **WHEN** a well-formed document contains duplicate refresh, misplaced lastactive or refresh zero
- **THEN** parsing SHALL return an invalid composition result

### Requirement: Own results and keep the operation synchronous

Constructed and parsed results SHALL remain usable after input reuse or another operation. The SIP body SHALL support independent copying. Bounded rendering SHALL fail when the destination is too short and report the exact count on success. Each operation SHALL be synchronous without SIP traffic, session state or timer work.

#### Scenario: Copy and render into caller storage

- **WHEN** the caller copies a composition body and tries a one-byte destination before retrying with sufficient capacity
- **THEN** the first write SHALL fail and the retry SHALL yield the complete XML and its counted length
