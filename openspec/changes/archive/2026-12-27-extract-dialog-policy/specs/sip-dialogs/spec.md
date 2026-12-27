## ADDED Requirements

### Requirement: Standalone dialog identity and routing policy

The Go dialog package SHALL derive case-sensitive branch keys, copy dialog
snapshots independently, and produce route sets from the SIP record routes
without constructing an endpoint.

#### Scenario: Preserve dialog orientation and route order

- **WHEN** a caller supplies a dialog-forming message with Call-ID, party tags and Record-Route rows
- **THEN** the selected orientation SHALL preserve the exact tags and each route set SHALL follow the accepted client or server order
