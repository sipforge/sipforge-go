## Purpose

Define typed SIP authentication fields, compatible Digest algorithm policy and client preparation for authenticated requests.

## ADDED Requirements

### Requirement: Typed Digest and opaque authentication information

The four challenge and authorization field roles SHALL retain their typed Digest parameters, recognized role, extension values and separate ordered instances. Independent copies SHALL own their contents. Authentication information fields SHALL carry opaque text.

#### Scenario: Preserve authentication field values

- **WHEN** a caller copies and serializes repeated challenge and authorization fields and opaque authentication information
- **THEN** reparsing SHALL preserve their correct field roles, order, values and quoting

### Requirement: Digest algorithm policy

Algorithm metadata SHALL expose canonical names and digest lengths independently of use policy. The client SHALL support SHA-256 and SHA-512-256 independently of TLS and SHALL permit MD5 only in the explicit compatible policy.

#### Scenario: Use the same policy with TLS enabled or disabled

- **WHEN** callers look up supported and unknown algorithm tokens under equivalent policy
- **THEN** lookup SHALL report the same algorithm support in both transport configurations

### Requirement: Digest credential and challenge selection

Installed credentials SHALL be copied and plain credentials SHALL prefer a specific ASCII case-insensitive realm match over wildcard. Each applicable realm SHALL use its first usable challenge and preserve that challenge's realm and origin or proxy role. Precomputed values SHALL only match their own algorithm.

#### Scenario: Select two supported realms

- **WHEN** a caller answers challenges with distinct eligible realms and ordered alternatives
- **THEN** the result SHALL contain separate fields for those realms using eligible credentials

### Requirement: Client proof and nonce progression

The client SHALL calculate the standardized Digest proof from the challenged request method and actual Request-URI. The modern profile SHALL select auth, send a nonempty client nonce and advance an eight-digit nonce count. The explicit legacy profile SHALL allow the omitted-algorithm no-qop calculation.

#### Scenario: Continue an eligible nonce

- **WHEN** a session prepares two fresh requests using the same modern challenge
- **THEN** both SHALL send the selected auth proof and the nonce count SHALL advance

### Requirement: Prepared Digest request renewal

Successful preparation SHALL return another owned reference with the prepared credentials, unchanged method, Call-ID and CSeq and a cleared Via branch. Strict routing SHALL use the already transmitted target for the proof, then restore the routing values. Unusable challenges SHALL produce no updated request.

#### Scenario: Renew through a strict hop

- **WHEN** a client answers the challenge of a strictly routed request
- **THEN** the credential SHALL identify the transmitted target
- **AND** preparing the restored request for routing SHALL select the same hop

### Requirement: Rejected and stale credentials

A repeated non-stale challenge for an existing proof in the same realm and role SHALL fail, including a change of nonce. An eligible stale challenge with a changed nonce SHALL replace the proof within the retry allowance and start the qop nonce count at one.

#### Scenario: Replace an expired nonce

- **WHEN** an eligible authenticated request is retried using a different stale nonce
- **THEN** preparation SHALL replace the applicable field and start its nonce count at one

### Requirement: Initial authorization and client credentials ownership

Initial authorization SHALL be absent by default. An explicit supported preference SHALL generate the selected origin field with an empty proof. Cloned clients SHALL own their credential copies. Attaching or detaching a live parent SHALL select inherited or local credentials respectively.

#### Scenario: Use explicitly configured initial authorization

- **WHEN** the caller prepares a fresh request with a compatible explicit preference
- **THEN** the prepared field SHALL carry the selected identity, realm, URI and algorithm with an empty proof
