## ADDED Requirements

### Requirement: Recoverable typed and malformed rows

Envelope parsing SHALL retain valid rows in encounter order around recoverable malformed rows. An optional diagnostic SHALL report syntax failures in encounter order with source line and header context when available, including a recognized field-name token on a missing-colon row.

#### Scenario: Recover from bad fields (handoff sip-message-envelope 14)

- **WHEN** an envelope contains a nonnumeric Max-Forwards and a missing-colon row between valid generic rows
- **THEN** the returned message SHALL retain the valid rows with or without diagnostics
- **AND** diagnostics SHALL identify each malformed row in encounter order

### Requirement: Standalone header list recovery and separators

Standalone list parsing SHALL append valid rows to a caller-supplied list. Recovery SHALL skip a recoverably invalid row by default. Stop-on-error SHALL return the valid prefix and the error. Complete rows SHALL accept CRLF separators and the counted end. The supported typed numeric profile SHALL recognize ampersand separators between its rows.

#### Scenario: Read complete rows and preserve a prefix on error (handoff sip-message-envelope 18–19)

- **WHEN** a caller parses CRLF-delimited rows, an ampersand-delimited numeric list or a list containing a malformed row
- **THEN** parsed rows SHALL retain encounter order
- **AND** stop-on-error SHALL return only the supplied rows and valid prefix
