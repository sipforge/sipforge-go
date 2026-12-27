## ADDED Requirements

### Requirement: Standalone authentication package

The Go auth package SHALL provide the supported Digest, AKA and Bearer operations on SIP messages independently of endpoint construction. Endpoint adapters SHALL preserve prepared request ownership, strict-route restoration and fresh transaction identity.

#### Scenario: Authenticate without an endpoint

- **WHEN** a caller imports the auth and sip packages and supplies SIP messages
- **THEN** the caller SHALL be able to prepare authorization, attach a challenge and verify a Digest request without constructing an endpoint

#### Scenario: Renew an endpoint-prepared request

- **WHEN** an existing sending owner receives an applicable challenge for a prepared request
- **THEN** renewal SHALL retain the existing request ownership rules, use the transmitted target, restore an intact strict route and clear the old Via branch before submission
