# Design

## Context

Implement [SIP authentication 1–18 and 20–22](../../../handoff/openspec/specs/sip-authentication/spec.md#L9). Connect the SIP header layer to the existing prepared request and routing state. Use [RFC 3261 §22](https://www.rfc-editor.org/rfc/rfc3261.html#section-22), [RFC 8760 §§2.4–2.7](https://www.rfc-editor.org/rfc/rfc8760.html#section-2.4), [RFC 7616 §§3.3–3.4](https://www.rfc-editor.org/rfc/rfc7616.html#section-3.3) and [RFC 2617 §3.2.2.1](https://www.rfc-editor.org/rfc/rfc2617.html#section-3.2.2.1) for the explicit legacy profile.

## Decisions

### Wire fields

In `sip`, expose distinct `HeaderWWWAuthenticate`, `HeaderProxyAuthenticate`, `HeaderAuthorization` and `HeaderProxyAuthorization` kinds for Digest. `Header.Digest() (DigestField, bool)` gives typed parameter access. `DigestParameter` has `Name, Value string` and `Quoted bool`. `DigestField.Parameter(name string) (string, bool)`, `Parameters() []DigestParameter`, `QOPOptions() []string` and `Stale() (bool, bool)` expose recognized and extension data. `sip.NewDigestHeader(kind HeaderType, params ...DigestParameter) (Header, error)` makes an independent field and applies role-specific quoting for known names. Preserve independent repeat instances, duplicates across fields and generic information header carriage. Unsupported schemes can stay as generic rows and are ineligible for Digest selection.

### Client policy

Expose `DigestAlgorithm` values `DigestMD5`, `DigestSHA256` and `DigestSHA512256`. `DigestAlgorithm.Info() (DigestAlgorithmInfo, bool)` exposes `Algorithm, Token, Size, HexSize`. `DigestPolicy{AllowMD5, LegacyNoQOP bool}` provides `Supports(DigestAlgorithm) bool` and `Lookup(token string) (DigestAlgorithm, bool)`. The zero policy enables base SHA-256 and SHA-512-256. MD5 and the no-qop calculation are opt-in. MD5 remains disabled under native FIPS. TLS enablement does not select the algorithm policy. Reuse standard Go hashes and `crypto/rand`, with no new dependency. Require `auth` for the modern exchange, including the modern absent-qop default. Reject unsupported session algorithms and auth-int-only offers. This covers the client portion of the modern challenge scenario. Server challenge generation is change 37.

`DigestCredential` has `Realm, Username string`, `Password []byte`, `HA1 string` in lowercase or uppercase hexadecimal, and `Algorithm DigestAlgorithm`. An omitted precomputed algorithm means MD5. Copy installed values. Select the most specific eligible plain credential under ASCII realm folding and allow wildcard plain credentials. Precomputed credentials bind the exact algorithm and realm spelling. Preserve the challenge realm in the emitted proof.

`NewDigestClient(DigestClientOptions) (*DigestClient, error)` accepts `Policy DigestPolicy`, `Initial *DigestInitialAuthorization` with `Realm string` and `Algorithm DigestAlgorithm`, and `MaxNonces, MaxStaleRetries int`. Zero limits select 256 tracked nonces and one stale replacement per prepared request. Methods `SetCredentials([]DigestCredential) error`, `Clone() *DigestClient` and `SetParent(*DigestClient) error` manage owned credentials. Live parent delegation uses the parent's credentials with the operation's own policy and nonce state. Detaching restores the local list. Reject cycles and document the serial delegation profile.

### Prepared requests

`(*DigestClient).Prepare(out *SendContext, challenge MessageView) (*SendContext, error)` computes eligible fields for a 401 or 407 and updates the prepared message in its caller-owned scope. Return an additional owned reference on success. `(*DigestClient).PrepareInitial(out *SendContext) error` applies only an explicit initial preference. Preserve the previous origin or proxy field for other realms and preserve request method, Call-ID and CSeq. Use the actual serialized target of the challenged send and then restore an intact strict route. Clear the old top Via branch for new registration. A later consumer owns CSeq increment on authenticated resubmission.

Select the first usable field within each realm and answer each applicable realm in handoff order. Use the exact realm value to group protection spaces and replace existing fields. Apply ASCII folding during plain credential selection. Reserve a new client nonce securely and advance the count per role, realm, identity, algorithm and server nonce. A non-stale repeat challenge for an existing proof refuses renewal even when its nonce changes. Stale replacement must carry a changed nonce and starts at count one. Apply a newly supplied credential to a fresh prepared request. Check limits and prepare all applicable headers before updating request rows or nonce state. Return distinguishable errors for missing challenges, unsupported algorithms, unsupported qop, unavailable and rejected credentials.

## Risks / Trade-offs

- Bound live nonce tracking. Refuse new state at the configured capacity instead of resetting a still-live nonce count.
- Untrusted field spelling is wire data. Preserve field roles and counted strings and avoid including credentials or proof inputs in errors.
- Keep any operation requiring message edits in the documented exclusive prepared-message scope.
