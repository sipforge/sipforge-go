# sip-authentication Specification

## Purpose
Define typed SIP authentication fields, compatible Digest algorithm policy and client preparation for authenticated requests.

## Requirements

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

### Requirement: Optional Digest challenge notification

For a participating client and an applicable 401 or 407, an installed handler SHALL receive the authentication client, an opaque continuation, the challenged prepared request and the challenge response. A handler that declines SHALL leave normal synchronous preparation available.

#### Scenario: Decline a 401 with configured credentials

- **WHEN** an installed handler sees the original request and 401 response and declines the challenge
- **THEN** normal Digest processing SHALL return a prepared request with applicable Authorization

### Requirement: Single-use deferred Digest continuation

A handler that accepts SHALL defer preparation for later use through its original sending owner. The application SHALL retain the prepared request and copy any borrowed response data it uses after the callback. A submission attempt or abandonment SHALL consume the accepted token at most once even on failure. Abandonment SHALL send no request.

#### Scenario: Install credentials after the challenge callback

- **WHEN** an application accepts a 407, retains the request and copies the response, installs credentials after callback return and resumes through the original sending owner
- **THEN** the new transaction SHALL carry Proxy-Authorization, the original Call-ID, an incremented CSeq and a fresh Via branch

#### Scenario: Consume after rejection or abandonment

- **WHEN** the owner rejects the first submission or the application abandons the accepted challenge
- **THEN** later calls using that continuation SHALL fail without submitting a renewed request

#### Scenario: Reject changed identity on a retained request

- **WHEN** the caller changes Call-ID or CSeq on a retained alias and attempts to resume
- **THEN** the token SHALL be consumed without preparing or submitting the changed request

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

### Requirement: REGISTER Digest continuation outcome

A deferred REGISTER challenge SHALL keep its admitted operation busy until the application resolves or abandons the continuation. A renewed REGISTER SHALL use the preserved Call-ID, successive CSeq and a fresh Via branch. Abandonment SHALL complete once with cancellation and the original challenge status and SHALL emit no renewed request.

#### Scenario: Resume or abandon the received registration challenge

- **WHEN** an application accepts a challenge then submits a valid renewal
- **THEN** its Authorization or Proxy-Authorization and successive wire identity SHALL be visible to the registrar

#### Scenario: Abandon a deferred origin challenge

- **WHEN** an application abandons an accepted 401 continuation
- **THEN** the terminal result SHALL carry cancellation and 401, and no retry SHALL be sent

### Requirement: REGISTER challenge decision readiness

The application SHALL be able to await processing of its handler decision. Copied continuation values SHALL share readiness and one claim. The readiness signal SHALL close after either acceptance or refusal and an accepted continuation SHALL be usable once readiness is signaled, subject to normal cancellation.

#### Scenario: Schedule an asynchronous challenge decision

- **WHEN** a handler publishes a copy of the offered continuation and returns acceptance
- **THEN** the application SHALL be able to wait for readiness and claim that copy without an endpoint ingress barrier

### Requirement: Standalone authentication package

The Go auth package SHALL provide the supported Digest, AKA and Bearer operations on SIP messages independently of endpoint construction. Endpoint adapters SHALL preserve prepared request ownership, strict-route restoration and fresh transaction identity.

#### Scenario: Authenticate without an endpoint

- **WHEN** a caller imports the auth and sip packages and supplies SIP messages
- **THEN** the caller SHALL be able to prepare authorization, attach a challenge and verify a Digest request without constructing an endpoint

#### Scenario: Renew an endpoint-prepared request

- **WHEN** an existing sending owner receives an applicable challenge for a prepared request
- **THEN** renewal SHALL retain the existing request ownership rules, use the transmitted target, restore an intact strict route and clear the old Via branch before submission
