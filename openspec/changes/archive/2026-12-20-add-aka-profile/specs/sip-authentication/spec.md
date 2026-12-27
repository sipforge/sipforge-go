## ADDED Requirements

### Requirement: Optional mobile AKA response preparation

An explicitly constructed mobile AKA client SHALL support AKAv1-MD5 and AKAv2-MD5 with the approved backend when the runtime policy permits their use. Algorithm metadata SHALL be available independently of support. The built-in backend SHALL authenticate AUTN and apply the configured sequence policy before producing a no-qop Digest response. When both versions apply to a realm, the client SHALL choose AKAv2.

#### Scenario: Answer a published conformance challenge

- **WHEN** an enabled built-in client receives each supported version of a valid no-qop challenge from the conformance inputs
- **THEN** its Authorization SHALL name the selected version and contain the expected Digest response

### Requirement: Scoped application AKA response

For a matching application-backed credential, the client SHALL retain installed credential bytes and call the supplied response operation once with the challenge, credential data, request method and prepared authorization parameters. A valid callback response SHALL be written to the selected authorization role. An unrelated offered realm without installed credentials or a previously sent proof SHALL NOT prevent that preparation.

#### Scenario: Reuse the credential input buffer

- **WHEN** the caller reuses the installed data buffer and the client prepares an applicable callback-backed challenge
- **THEN** the callback SHALL receive the original data and present method and target, and its response SHALL appear in the prepared header

### Requirement: AKA refusal preserves the prepared request

A disabled profile, invalid network token, rejected sequence policy or failed application callback SHALL yield no renewed request. The client SHALL propagate the selected callback error.

#### Scenario: An invalid second built-in token blocks provider calls

- **GIVEN** multiple matching realms and an invalid AUTN for a later built-in offer
- **WHEN** the client prepares the challenge
- **THEN** it SHALL refuse the challenge before invoking any response or sequence policy callback

#### Scenario: Fail the matching application callback

- **WHEN** the sole applicable response callback returns an application error
- **THEN** preparation SHALL return that error and leave the challenge attempt unrenewed
