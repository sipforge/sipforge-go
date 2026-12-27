## ADDED Requirements

### Requirement: Enclosing address field scope

An enclosing address field that offers both address forms SHALL require angle brackets for an embedded URI with a literal comma, semicolon or question mark. URI parameters inside brackets SHALL remain part of the URI. Parameters after a bare address or after closing brackets SHALL be field parameters.

#### Scenario: Distinguish URI and field parameters (handoff sip-uris 15)

- **WHEN** a caller parses a bracketed URI with URI parameters and enclosing field parameters, or a bare address with a field parameter
- **THEN** the parser SHALL retain the distinct parameter scopes
- **AND** the writer SHALL emit the URI parameters inside brackets and the field parameters after them
