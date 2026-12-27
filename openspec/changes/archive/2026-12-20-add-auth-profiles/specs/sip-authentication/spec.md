## ADDED Requirements

### Requirement: Named Bearer authorization fields

The SIP codec SHALL construct Authorization and Proxy-Authorization with the Bearer scheme and independent quoted token, username and realm parameters. It SHALL preserve the selected role and values through serialization and reparsing.

#### Scenario: Write and parse both credential roles

- **WHEN** a caller constructs the two named Bearer credential roles with tokens, identities and realms
- **THEN** each output SHALL represent the three quoted values and SHALL reparse in its selected role

### Requirement: Opt-in initial Bearer REGISTER

A named Bearer client SHALL retain installed credentials independently of input storage. Initial REGISTER preparation SHALL leave authorization untouched by default. When explicitly enabled it SHALL prepare the origin Authorization field with the installed values.

#### Scenario: Reuse the initial credential buffers

- **WHEN** the caller reuses the supplied buffers and prepares an initial REGISTER with enablement
- **THEN** the prepared origin field SHALL carry the original token, username and realm

#### Scenario: Replace previously prepared credentials

- **WHEN** an enabled preparer receives a REGISTER with repeated named origin Bearer fields of the same realm
- **THEN** it SHALL keep one updated field for that realm and preserve unrelated fields

### Requirement: Separate Bearer preparation from Digest renewal

Digest renewal SHALL report an unsupported scheme for an applicable Bearer-only offer. It SHALL produce no updated request on that outcome.

#### Scenario: Present a typed Bearer challenge

- **WHEN** a 401 or 407 contains a sole applicable Bearer challenge
- **THEN** Digest renewal SHALL refuse the scheme without modifying or submitting the original request

#### Scenario: Choose Digest from mixed offers

- **WHEN** renewal successfully selects a Digest offer for the same role and realm as an existing named Bearer credential
- **THEN** the renewed request SHALL carry the selected Digest credential and preserve unrelated fields
