## ADDED Requirements

### Requirement: Ordered server Digest challenges

An origin server SHALL attach separate WWW-Authenticate Digest fields to a prepared 401 and a proxy SHALL attach separate Proxy-Authenticate fields to a prepared 407. The configured realm and enabled algorithm SHALL be emitted. Same-realm algorithms SHALL remain distinct and in the caller's preference order. ACK and CANCEL SHALL receive no Digest challenge.

#### Scenario: Attach preferred challenges

- **WHEN** an application attaches distinct enabled Digest algorithms in preference order to a prepared response
- **THEN** the ordered fields SHALL retain their role and the original response status

### Requirement: Independent challenge parameters

A server challenge SHALL preserve supplied nonce, opaque, qop offer and stale state. Omitted nonce and opaque SHALL be filled independently and omitted qop SHALL offer auth.

#### Scenario: Answer a default modern challenge

- **WHEN** the server creates an enabled modern offer using defaults and a matching client answers it
- **THEN** the challenge and resulting authorization SHALL both carry auth qop

### Requirement: Applicable server credentials and lookup

Verification SHALL select an authorization in the configured role and realm. Missing, unsupported or syntactically invalid credentials SHALL be refused before lookup and suggest the role's challenge status. A usable field SHALL invoke one synchronous credential lookup with the account, realm, receive context and selected field. ACK and CANCEL SHALL produce no challenge suggestion.

#### Scenario: Look up a selected proxy credential

- **WHEN** a request supplies an applicable supported Proxy-Authorization
- **THEN** the verifier SHALL invoke the lookup once with the selected proxy credential and original receive context

### Requirement: Digest proof verification and local outcome

Verification SHALL distinguish supported valid proofs, invalid proofs and account lookup outcomes. An enabled valid proof with a supplied password or HA1 SHALL produce local success and suggest 200. Proof mismatch and account lookup failure SHALL suggest 403. The result SHALL be available to application authorization and verification SHALL emit no SIP response.

#### Scenario: Verify modern and selected legacy proofs

- **WHEN** the verifier compares valid proofs under enabled policies, including explicit legacy MD5 where supported
- **THEN** the proof SHALL produce local success
- **AND** no automatic response SHALL be transmitted
