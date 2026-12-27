## ADDED Requirements

### Requirement: Standalone SIP route planning

The Go routing package SHALL calculate request plans and response targets
from SIP messages and transport metadata without an endpoint or network I/O.
Endpoint preparation SHALL use that policy while retaining ownership of
reversible message edits and admission of live transports.

#### Scenario: Inspect a strict first Route

- **WHEN** a caller plans a request with a strict first Route and a SIPS requirement
- **THEN** the plan SHALL preserve secure transport selection, identify the strict rewrite and leave the message unchanged

#### Scenario: Select a response host from Via

- **WHEN** a caller provides a request Via with received and maddr values
- **THEN** the datagram response target SHALL prefer maddr and the reliable response target SHALL prefer received while both retain sent-by as the reference identity
