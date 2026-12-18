# sip-authentication Specification

## Purpose

Define the SIP challenge and credential fields, authentication session operations, Digest verification outcomes, and the supported Bearer and optional AKA profiles. Preparation and verification are separate from transport, SIP transaction handling and application authorization.

## Requirements

### Requirement: Typed Digest challenges

WWW-Authenticate and Proxy-Authenticate SHALL expose typed Digest challenges with their own field identities. They SHALL recognize the Digest scheme and standard parameter names without regard to ASCII case and expose the supplied realm, domain, nonce, opaque, stale flag, algorithm, qop offer and extension parameters.

#### Scenario: Parse a quoted choice and an extension

- **WHEN** a caller parses a mixed-case Digest challenge in each field family with qop `"auth,auth-int"`, stale true and a named extension
- **THEN** each result SHALL retain its own field identity and expose the qop list, stale flag and supplied extension separately

### Requirement: Typed Digest credentials

Authorization and Proxy-Authorization SHALL expose distinct typed Digest credential fields. They SHALL expose the supplied username, realm, nonce, URI text, response text, algorithm, cnonce, opaque, qop, nonce count and extensions. Successful decoding alone SHALL offer no proof-verification result.

#### Scenario: Parse a SHA-256 credential

- **WHEN** the caller parses a Digest Proxy-Authorization field with a quoted 64-digit response, `qop=auth`, `nc=00000001` and an extension
- **THEN** it SHALL expose the response text, qop, nonce count and extension under the Proxy-Authorization identity

### Requirement: Independent authentication field copies

An independent copy of a typed Digest challenge or credential SHALL retain its values after the source storage is released. Serializing and reparsing it SHALL preserve those values and its field identity, using the quoting conventions of RFC 7616 §§3.3–3.4 and the SIP grammar in RFC 8760 §2.7.

#### Scenario: Release a copied field's source

- **WHEN** the caller independently copies a Digest challenge with a multi-value qop offer and a credential with a quoted response, releases their original storage and serializes and reparses the copies
- **THEN** the reparsed values SHALL retain the challenge list, response text and original header roles

### Requirement: Separate authentication field instances

WWW-Authenticate, Proxy-Authenticate, Authorization and Proxy-Authorization SHALL preserve successive instances of the same field as separate ordered entries, consistent with RFC 3261 §7.3.1.

#### Scenario: Write two alternative challenges

- **GIVEN** separate SHA-256 and MD5 WWW-Authenticate entries in that order
- **WHEN** the response is serialized
- **THEN** it SHALL contain two separate WWW-Authenticate fields in that order

### Requirement: Authentication information carriage

Authentication-Info and Proxy-Authentication-Info SHALL support generic string carriage of the supplied field value. Generic carriage SHALL be independent of mutual authentication or application of nonce updates.

#### Scenario: Preserve an information field value

- **WHEN** a caller parses and serializes each information field with a value containing `nextnonce` and `qop`
- **THEN** each field SHALL carry the supplied contents without interpreting those parameters

### Requirement: Digest algorithm metadata and availability

The authentication capability SHALL distinguish algorithm metadata from operational support. MD5, SHA-256 and SHA-512-256 descriptors SHALL expose respective raw lengths of 16, 32 and 32 bytes and hexadecimal lengths of 32, 64 and 64 characters. In the OpenSSL profile all three SHALL be usable and discoverable by case-insensitive SIP token. In the verified no-TLS profile only MD5 among these algorithms SHALL be usable and discoverable by token.

#### Scenario: Compare two supported build profiles

- **WHEN** the caller compares metadata by type and lookup of `sHa-256` in the OpenSSL and no-TLS profiles
- **THEN** both SHALL describe a 32-byte SHA-256 digest by type
- **AND** only the OpenSSL profile SHALL resolve that token and report it usable

#### Scenario: Unknown algorithm token

- **WHEN** the caller queries an unregistered algorithm token
- **THEN** no descriptor SHALL be returned for the token

### Requirement: Client credential installation and realm selection

A client authentication session SHALL retain installed credentials independently of their input storage. In the plain-password profile it SHALL prefer a specific ASCII case-insensitive realm match over the wildcard realm `*`. With no specific match it SHALL use an available wildcard. The response SHALL retain the challenge realm and use the selected identity.

#### Scenario: Specific realm takes precedence

- **GIVEN** a wildcard credential followed by a credential for `fixture.realm`
- **WHEN** the client answers a challenge for `Fixture.Realm`
- **THEN** the result SHALL use the specific credential and preserve `Fixture.Realm` as the response realm

#### Scenario: Wildcard serves an otherwise unmatched realm

- **WHEN** a supported challenge names a realm for which only a wildcard credential applies
- **THEN** the result SHALL use the wildcard identity and the challenged realm

### Requirement: Digest response role

A client answering a 401 WWW-Authenticate challenge SHALL prepare Authorization. A client answering a 407 Proxy-Authenticate challenge SHALL prepare Proxy-Authorization. Credentials for separately answered origin and proxy realms SHALL remain distinguishable on the prepared request.

#### Scenario: Answer a proxy followed by an origin challenge

- **GIVEN** a request with an applicable prepared Proxy-Authorization from a 407
- **WHEN** a 401 from a different realm is answered
- **THEN** the prepared request SHALL carry the origin Authorization and the existing Proxy-Authorization for their respective realms

### Requirement: Digest proof output

The credential SHALL carry the challenged send's Request-URI as its quoted `uri`. With a matching password and available base algorithm, the response SHALL follow RFC 7616 §§3.4.1–3.4.5 using that URI, the request method, challenge and selected qop. It SHALL identify the explicit algorithm and carry lowercase hexadecimal of the algorithm's size, the selected username and the supplied realm, nonce and any opaque value.

#### Scenario: Calculate three ordinary auth proofs

- **GIVEN** an OPTIONS request to `sip:service@example.test` with a loose Route through a different host
- **WHEN** a client answers separate synthetic `auth` challenges using MD5, SHA-256 and SHA-512-256 in the OpenSSL profile
- **THEN** each credential URI SHALL be the quoted Request-URI `sip:service@example.test`
- **AND** each response SHALL match its independent reference for that URI and OPTIONS and contain 32, 64 and 64 lowercase hexadecimal digits, respectively

### Requirement: Precomputed Digest credential compatibility

A precomputed credential SHALL supply the algorithm-specific initial credential digest for matching challenges. The ordinary session profile SHALL interpret an omitted credential algorithm as MD5. A precomputed digest for one algorithm SHALL be ineligible for a different algorithm.

#### Scenario: Match the proof algorithm

- **GIVEN** a reference plain-password SHA-256 proof for fixed inputs including nonce, nonce count and cnonce
- **WHEN** the client answers SHA-256 with those same proof inputs and a matching precomputed SHA-256 credential, and separately tries that credential for MD5
- **THEN** the first result SHALL match the corresponding plain-password proof and the second SHALL report no compatible credential

### Requirement: Digest auth quality of protection

In the supported qop profile a client SHALL select `auth` from an offer containing `auth` and `auth-int`. It SHALL include a nonempty client nonce and an eight-digit hexadecimal nonce count. Under the same applicable nonce, a later authenticated request SHALL advance that count. An `auth-int`-only challenge SHALL report unsupported qop in this profile.

#### Scenario: First and subsequent use of a nonce

- **GIVEN** a usable Digest challenge with an `auth-int,auth` offer
- **WHEN** the client authenticates two fresh requests using the same applicable nonce
- **THEN** both SHALL select `auth` and the counts SHALL be `00000001` and `00000002`, respectively

#### Scenario: Unsupported offered protection

- **WHEN** the sole otherwise usable challenge offers only `auth-int`
- **THEN** preparation SHALL report unsupported qop without a renewed request

### Requirement: Legacy Digest without qop

The legacy client profile SHALL support calculation for a challenge with both algorithm and qop omitted, using MD5 and the no-qop calculation of RFC 2617 §3.2.2.1. In that profile the prepared response SHALL omit algorithm and qop.

#### Scenario: Calculate for a legacy challenge

- **WHEN** the legacy client answers an ordinary challenge with no algorithm or qop
- **THEN** it SHALL produce a matching legacy MD5 response without introducing either field

### Requirement: Modern Digest qop

In modern SIP Digest exchanges, a generated challenge SHALL supply qop and the corresponding authorization SHALL carry the selected qop as specified by RFC 8760 §2.6. That standard permits receiving an absent qop for compatibility and defines its default as `auth` for the modern exchange. The separate legacy calculation applies in its own profile.

#### Scenario: Send and answer a modern auth challenge

- **WHEN** a modern Digest server challenges using its default qop and a matching client answers
- **THEN** the challenge SHALL offer `auth` and the prepared credential SHALL select `auth`

### Requirement: Digest challenge choice

A client without an overriding local selection policy SHALL select the first usable Digest offer within a realm, following the recommended preference order in RFC 8760 §2.4. An unsupported offer SHALL leave subsequent supported offers eligible.

#### Scenario: Follow ordered offers within one realm

- **GIVEN** one realm with ordered offers for an unsupported algorithm, SHA-256 and MD5, and matching credentials for both usable algorithms
- **WHEN** the client prepares an authorization without a selection override
- **THEN** it SHALL answer the SHA-256 offer

### Requirement: Multiple applicable Digest realms

When the client answers multiple separate supported challenges for distinct realms, it SHALL prepare separate credential field values for the respective realm, nonce and identity.

#### Scenario: Answer two origin protection realms

- **WHEN** an origin 401 offers a supported challenge each for two distinct realms and the client answers both with matching credentials
- **THEN** it SHALL produce a separate Authorization value for each challenge with its corresponding identity and nonce

### Requirement: Challenge preparation refusal

A challenged request with no usable realm credential SHALL report unavailable credentials. A 401 without challenge fields SHALL report a missing challenge. A sole challenge specifying an unsupported algorithm SHALL report unsupported algorithm. These failures SHALL return no renewed request.

#### Scenario: Request cannot be renewed

- **WHEN** the client separately receives a challenge for an unmatched realm, a 401 without challenge fields and a sole Digest challenge naming unsupported SHA-256-sess
- **THEN** it SHALL report unavailable credentials, missing challenge and unsupported algorithm respectively and yield no renewed request

### Requirement: Renewal of a prepared request

Successful Digest preparation SHALL update the prepared request and return an additional owned transmit reference to that request. It SHALL preserve the request method, Call-ID and CSeq value, and clear the previous top Via branch for the next send.

#### Scenario: Prepare a challenged request for another send

- **GIVEN** a request with an existing top Via branch that receives a supported challenge
- **WHEN** preparation succeeds
- **THEN** the caller SHALL receive an additional owned reference to the updated request with preserved method, Call-ID and CSeq and no former branch

### Requirement: Digest URI with a strict Route

When the original send used a strict Route rewrite, Digest renewal SHALL base the credential URI and calculation on the request target used for that send. It SHALL restore the original routing shape for another routing preparation.

#### Scenario: Renew a request sent through a strict hop

- **WHEN** the client renews a strictly routed request after a supported challenge
- **THEN** the credential URI SHALL reflect the previously transmitted target
- **AND** preparing the restored request for routing again SHALL choose the same strict hop

### Requirement: Authenticated resubmission identity

When a sending consumer re-originates a request as a new transaction in response to a challenge, it SHALL increment CSeq, preserve Call-ID and use a fresh Via branch, consistent with RFC 3261 §§8.1.1.7 and 22.2–22.3.

#### Scenario: Submit the prepared credential

- **WHEN** an asynchronous authentication continuation sends a renewed REGISTER as a new transaction
- **THEN** its wire CSeq SHALL be one higher, its Call-ID SHALL be unchanged and its Via branch SHALL differ from those of the challenged request

### Requirement: Rejected credential and stale nonce

A repeated non-stale challenge using the same nonce on an already authenticated request SHALL report failed credentials without a renewed request. On the first stale renewal with a new nonce, an applicable installed credential and retry allowance remaining, the client SHALL produce a replacement proof. With qop `auth`, the new nonce count SHALL start at one.

#### Scenario: Refusal and stale renewal

- **GIVEN** an authenticated request with qop `auth`, its applicable installed credential and enough allowance for a first stale renewal
- **WHEN** the client receives the same non-stale challenge or, in a separate exchange, a stale challenge carrying a new nonce
- **THEN** the first SHALL produce a failed credential result without renewal
- **AND** the stale exchange SHALL produce a replacement field using the new nonce and nonce count `00000001`

### Requirement: Initial Digest authorization preference

In the default client profile a fresh request initialized through a session SHALL leave Authorization absent, including after an earlier Digest exchange. With explicit initial authorization enabled and SHA-256 selected, it SHALL prepare Authorization with the identity, realm, URI and algorithm and an empty response.

#### Scenario: Prepare an initial request with explicit preference

- **WHEN** a fresh request is initialized before any challenge with initial authorization enabled and a matching SHA-256 preference
- **THEN** it SHALL carry the selected identity and algorithm and an empty Digest response

### Requirement: Cloned and delegated client credentials

A standalone cloned client session SHALL keep its copied credentials after release of the original session. In the supported serial delegation profile a client using a live parent session SHALL use that parent's credentials. Detaching the parent SHALL restore selection from the client's own installed credentials.

#### Scenario: Clone survives source release

- **WHEN** a cloned standalone session answers a challenge after the source session has been released
- **THEN** its copied matching credential SHALL remain available

#### Scenario: Switch back to local credentials

- **WHEN** a client answers a challenge with an attached parent and answers an equivalent challenge after detaching it
- **THEN** it SHALL use the parent identity first and its own matching identity after detachment

### Requirement: Server challenge attachment

The server-role operation SHALL append a Digest WWW-Authenticate field to a prepared 401. The proxy-role operation SHALL append Digest Proxy-Authenticate to a prepared 407. The field SHALL carry the configured realm and selected algorithm. Repeated attachment SHALL preserve the order supplied by the caller and leave the response status unchanged.

#### Scenario: Attach preferred algorithms in order

- **WHEN** a caller attaches SHA-512-256, SHA-256 and MD5 challenges in that order to a prepared 407 with a proxy role
- **THEN** the three Proxy-Authenticate fields SHALL retain that order and the response SHALL remain 407

### Requirement: Wire order of same-realm Digest offers

When one issuer originates multiple Digest challenges for a single realm, each offered algorithm SHALL occur once in its own field. The issuer SHALL supply those fields in descending preference order, following RFC 8760 §2.3. The issuer supplies that order to the attachment operation.

#### Scenario: Send two alternatives in server preference order

- **GIVEN** one issuer and realm with SHA-256 preferred over MD5
- **WHEN** the server sends both as alternatives for that realm
- **THEN** it SHALL send one challenge for SHA-256 followed by one for MD5

### Requirement: Server challenge parameters

Challenge creation SHALL retain supplied nonce, opaque and qop offer values independently of input storage and expose the supplied stale state. Omitted nonce and opaque values SHALL be generated as nonempty values, and the default qop offer SHALL be `auth`. The legacy MD5 challenge operation SHALL identify MD5.

#### Scenario: Preserve the supplied values

- **WHEN** the caller attaches a stale challenge with explicit nonce, opaque and qop offer and overwrites their source buffers
- **THEN** the challenge SHALL retain the original nonce, opaque and offer and expose stale true

#### Scenario: Fill omitted fields

- **WHEN** the caller uses the legacy MD5 challenge operation with nonce, opaque and qop omitted
- **THEN** the result SHALL identify MD5, include nonempty nonce and opaque and offer `auth`

### Requirement: Select applicable server credentials

The origin verifier SHALL look for Authorization for its configured realm. The proxy verifier SHALL look for Proxy-Authorization for its realm. If the applicable credentials are absent, it SHALL report no applicable authorization, suggest 401 for origin or 407 for proxy and perform no credential lookup.

#### Scenario: Other role or realm only

- **WHEN** an origin request contains only proxy credentials or only origin credentials for a different realm
- **THEN** verification SHALL report no applicable authorization, suggest 401 and make no credential callback

### Requirement: Server credential lookup context

For one applicable supported Digest candidate, the synchronous verifier SHALL invoke the configured lookup once with the account name and configured realm. The extended callback SHALL also receive the request's receive context and selected credential field. The caller SHALL keep this data valid while it is in use.

#### Scenario: Lookup selected proxy credentials

- **WHEN** an applicable Proxy-Authorization field is verified using the extended callback
- **THEN** the callback SHALL run once before return with the account and realm and access to that request and credential

### Requirement: Server Digest verification success

The verifier SHALL accept a valid `auth` proof under an available MD5, SHA-256 or SHA-512-256 profile when lookup supplies a matching password or algorithm-specific precomputed credential. It SHALL return local success and suggest 200. The supported legacy MD5 receive profile SHALL also accept the matching legacy proof with algorithm and qop omitted.

#### Scenario: Check supported proof variants

- **WHEN** the verifier checks ordinary valid proofs for the three available algorithms in the OpenSSL profile with matching lookup results
- **THEN** each SHALL return local success and suggest 200

#### Scenario: Receive a legacy MD5 proof

- **WHEN** a proxy verifier checks a valid legacy MD5 proof without algorithm or qop using a matching precomputed credential with algorithm omitted
- **THEN** it SHALL return local success and suggest 200

### Requirement: Reject unavailable server algorithms

With an applicable Digest field naming an unavailable algorithm, the verifier SHALL report unsupported algorithm before credential lookup. The server role SHALL suggest 401 and the proxy role SHALL suggest 407.

#### Scenario: Refuse SHA-256 in the no-TLS profile

- **WHEN** the origin and proxy verifiers in the no-TLS profile separately receive their otherwise applicable SHA-256 credentials
- **THEN** each SHALL report unsupported algorithm without looking up credentials and suggest 401 or 407 according to its role

### Requirement: Server proof and account errors

When the supplied response differs from the computed proof, the verifier SHALL report digest mismatch and suggest 403. When lookup reports an absent or disabled account, the verifier SHALL return that lookup outcome and suggest 403.

#### Scenario: Applicable credential fails verification

- **WHEN** verification separately encounters a mismatching response under a supported algorithm and an applicable account reported disabled
- **THEN** it SHALL distinguish digest mismatch from disabled account and suggest 403 for both

### Requirement: Verification result and authorization policy

Verification SHALL return a local outcome and optional suggested SIP status without sending a response. Applications SHALL apply nonce freshness, replay prevention, credential URI acceptability and authorization policy separately from local verification.

#### Scenario: Valid proof does not send a SIP response

- **WHEN** verification succeeds for an applicable request
- **THEN** the caller SHALL receive the local result and the verifier SHALL send no SIP packet as part of the call

### Requirement: Deferred challenge notification

A participating client with a configured handler SHALL notify the application of a 401 or 407 with the authentication session, opaque continuation token, challenged request, challenge response and configured context. A handler that declines the challenge SHALL leave normal synchronous processing available.

#### Scenario: Decline application handling of a 401

- **GIVEN** a participating client with an installed matching credential
- **WHEN** its handler receives the 401 context and declines handling
- **THEN** normal processing SHALL prepare an Authorization response to that challenge

### Requirement: Deferred challenge continuation

When the handler accepts a challenge, the client SHALL allow later submission with the token. The application SHALL eventually submit or abandon it with the session and owner live and SHALL retain message data it uses after the callback. A submission attempt or abandonment SHALL consume the single-use token even if submission fails.

#### Scenario: Prepare credentials after callback return

- **WHEN** an application accepts a 407, retains the challenged transmit context and a copy of the received response, then configures credentials and submits a renewed request with the token
- **THEN** the client SHALL send a request bearing the applicable Proxy-Authorization field

### Requirement: Abandon a deferred challenge

The application SHALL be able to abandon an accepted challenge without submitting a renewed request. In the verified registration-client profile, abandonment SHALL complete the operation with cancellation and retain the original challenge status in that completion.

#### Scenario: Abandon an accepted 401

- **WHEN** the handler accepts a registration client's 401 and subsequently abandons it with the continuation token
- **THEN** the registration operation SHALL report cancellation with challenge status 401 and send no renewed request

### Requirement: Named-parameter Bearer representation

In the named-parameter compatibility profile, a caller SHALL be able to construct and serialize Authorization and Proxy-Authorization with scheme Bearer and quoted named parameters for the supplied token, username and realm. This field representation is distinct from the token form of RFC 8898 §2.1.3.

#### Scenario: Serialize both header roles

- **WHEN** a caller constructs each Bearer credential field with a synthetic token, username and realm
- **THEN** serialization SHALL preserve its selected role and the three supplied parameter values

### Requirement: Initial Bearer authorization preference

In the tested initial REGISTER profile a client with installed Bearer credentials SHALL leave Authorization absent by default. With initial authorization enabled, it SHALL prepare origin Authorization using the supplied token, username and realm. It SHALL keep the credential values independently of the caller's input storage.

#### Scenario: Opt in to an initial Bearer field

- **WHEN** the caller enables initial authorization, installs Bearer credentials and subsequently prepares an initial REGISTER after reusing the input buffers
- **THEN** the request SHALL carry an Authorization field with the installed values

### Requirement: Bearer challenge handling scope

The initial Bearer credential profile SHALL keep challenge renewal separate from initial field generation. A Bearer challenge presented to an operation supporting Digest renewal only SHALL report unsupported scheme and produce no renewed request.

#### Scenario: Submit a typed Bearer challenge to Digest renewal

- **WHEN** the caller supplies a typed Bearer challenge as the sole input challenge to the Digest renewal operation
- **THEN** the operation SHALL report unsupported scheme without a renewed request

### Requirement: Enabled AKA algorithm profile

Client-side Digest AKA SHALL support AKAv1-MD5 and AKAv2-MD5 when the optional AKA profile and its backend are enabled. Metadata availability alone SHALL be insufficient to establish operational support.

#### Scenario: Check an enabled built-in AKA profile

- **GIVEN** enabled AKA with the built-in response operation and a valid no-qop challenge based on ETSI TS 135 208 V16.0.0 §4.3.1 Test Set 1
- **WHEN** the client prepares each of AKAv1-MD5 and AKAv2-MD5
- **THEN** its Authorization SHALL name the selected algorithm and the response SHALL match the independent conformance reference under RFC 3310 §§3.2–3.3 or RFC 4169 §2.1, respectively

### Requirement: Application-provided AKA response

For one matching extended credential in the enabled AKA profile, preparation SHALL invoke its response callback once with the challenge, credential, method and prepared Digest response fields. The operation SHALL retain credential bytes independently of the input storage and place the supplied response in Authorization with the selected AKA algorithm.

#### Scenario: Complete a challenge with a supplied response

- **WHEN** the caller prepares a response to an enabled AKAv2-MD5 challenge using a matching callback credential after reusing its input buffer
- **THEN** the callback SHALL receive its preserved credential data and the request method and target
- **AND** preparation SHALL expose the callback response and AKAv2-MD5 in Authorization

### Requirement: AKA response callback failure

The enabled AKA operation SHALL propagate an error returned by the sole matching response callback and return no renewed request.

#### Scenario: The AKA application cannot answer

- **WHEN** the sole matching AKA response callback returns a chosen error
- **THEN** preparation SHALL return that error without a renewed request
