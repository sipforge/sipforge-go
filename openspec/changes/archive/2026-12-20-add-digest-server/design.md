# Design

## Context

Implement [SIP authentication 23–31](../../../handoff/openspec/specs/sip-authentication/spec.md#L240) and close the [modern qop exchange](../../../handoff/openspec/specs/sip-authentication/spec.md#L140). Follow [RFC 8760 §§2.3 and 2.6–2.7](https://www.rfc-editor.org/rfc/rfc8760.html#section-2.3) and [RFC 7616 §§3.3–3.4](https://www.rfc-editor.org/rfc/rfc7616.html#section-3.3).

## Decisions

Expose `DigestRole` with `DigestOrigin` and `DigestProxy`. A zero role option selects origin. `NewDigestServer(DigestServerOptions) (*DigestServer, error)` sets `Role DigestRole`, `Realm string`, `Policy DigestPolicy` and `Lookup func(DigestLookup) (DigestCredential, error)`. The configuration is immutable. A nil lookup supports challenge-only use. The lookup scope carries `Username, Realm string`, `Algorithm DigestAlgorithm`, `Receive *ReceiveContext` and `Authorization sip.Header`. The callback is synchronous and must support concurrent requests if the application shares the server across them.

`(*DigestServer).AttachChallenge(out *SendContext, options DigestChallengeOptions) error` appends one field to a caller-owned 401 or 407 matching the configured role. Options carry `Algorithm DigestAlgorithm`, `Nonce, Opaque string`, `QOP []string` and `Stale bool`. Zero algorithm selects SHA-256. Missing nonce and opaque use independent values from standard randomness. The default qop is auth. Validate and copy all values before appending. Reject duplicate known algorithms for the same exact realm and role, including manually prepared existing Digest rows. The order of separate offers follows the caller's attachment order.

`(*DigestServer).Verify(in *ReceiveContext) (DigestVerification, error)` selects the first applicable typed or manually prepared Digest field by exact configured realm and role. `DigestVerification` provides `SuggestedStatus int`, `Algorithm DigestAlgorithm`, `Username, Realm, URI, Nonce, CNonce string` and `NonceCount uint32`. Verify uses immutable request data and one lookup for an applicable, supported, structurally valid proof. Empty identities in a lookup result inherit the queried identity and realm. Validate a nonempty returned identity against the account and realm. Validate proof length, syntax, qop and algorithm before lookup. Compare the computed proof with a validated equal-length proof in constant time. Use the proof's syntactically valid Request-URI while leaving forwarded URI acceptability to the application. Legacy no-qop MD5 requires its explicit policy.

Use distinct outcomes for missing authorization, algorithm or qop refusal, invalid authorization, returned lookup error and proof mismatch. Return suggested 401 or 407 for no applicable or unsupported input, 403 for account or proof failure and 200 for successful proof verification. Expose `ErrDigestNoAuthorization`, `ErrInvalidDigestAuthorization` and `ErrDigestProofMismatch` and reuse the algorithm, qop and credential errors. Status suggestions are data. The verifier emits no response and the application owns nonce freshness, replay prevention, acceptable forwarded URI and service authorization.

## Risks / Trade-offs

- Fresh generated nonce values supply unpredictable challenge inputs. The application owns admission and lifetime checks for both generated and supplied values.
- This change preserves client and TLS policy independence. The verified Go profile uses optional MD5 outside native FIPS and modern SHA algorithms by default.
