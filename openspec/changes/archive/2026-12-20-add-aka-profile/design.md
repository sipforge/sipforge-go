# Design

## Context

The maintainer approved a built-in MILENAGE backend using Go `crypto/aes` for the intended mobile SIP profile and distribution. The backend is independently implemented from the algorithm specification. Tests use the published conformance inputs and an independently calculated Digest expectation. [ETSI TS 135 206 V16.0.0](https://www.etsi.org/deliver/etsi_ts/135200_135299/135206/16.00.00_60/ts_135206v160000p.pdf) · [ETSI TS 135 208 V16.0.0, §4.3.1](https://www.etsi.org/deliver/etsi_ts/135200_135299/135208/16.00.00_60/ts_135208v160000p.pdf)

The mobile-use decision and provenance are recorded in [progress](../../../../docs/progress.md#39b-add-aka-profile). The standard library provides the AES primitive. Its platform-dependent implementation properties remain those documented by Go. [ETSI use statement](https://portal.etsi.org/new3g/tb/other/algorithms.htm) · [Go AES documentation](https://pkg.go.dev/crypto/aes@go1.25.0) · [Go license](https://go.dev/LICENSE)

## Goals / Non-Goals

- Support the approved no-qop AKAv1-MD5 and AKAv2-MD5 client profiles using the built-in backend or a scoped application callback.
- Authenticate the server token and allow the mobile owner to validate and persist the sequence number before emitting credentials.
- Keep ordinary Digest policy and credential selection independent.
- Reserve sequence resynchronization, session key use, other algorithm families and server-side AKA for their own profiles.

## Decisions

Add `DigestAKAv1MD5` and `DigestAKAv2MD5` algorithm metadata with a 16-byte digest. The ordinary Digest policy does not enable these values. The client API requires explicit construction and supported native Go policy.

```go
type AKAPrepareInput struct {
    Challenge, Authorization sip.Header
    Method                    sip.Method
    Credential                []byte
}

type AKACredential struct {
    Realm, Username string
    Key, OPc        []byte
    AcceptSequence  func([6]byte) error
    Data            []byte
    Respond         func(AKAPrepareInput) (string, error)
}

type AKAClient struct { /* private */ }

func NewAKAClient(credentials ...AKACredential) (*AKAClient, error)
func (client *AKAClient) Supports(algorithm DigestAlgorithm) bool
func (client *AKAClient) Prepare(out *SendContext, challenge MessageView) (*SendContext, error)
```

A credential has one exact realm and username and selects either 16-byte Key and OPc with an application sequence policy or Respond with optional opaque Data. Constructor input bytes are copied. The built-in sequence policy receives an authenticated 48-bit SQN and accepts/records freshness atomically according to the application. An application backend owns verification and freshness for its callback offers. Independent requests may prepare concurrently, and application policies and callbacks must support that use or serialize their own state. The client runs callbacks without internal locks.

The root client handles 401 and 407 according to their origin and proxy roles. It selects AKAv2 when both versions are offered for a realm. It skips unrelated realms without installed credentials when the request carries no proof for that realm and role. Profiles disabled by native Go FIPS policy, unsupported qop on a matching offer, unavailable credentials for every realm and malformed matching challenges fail before invoking the response operation. No-qop challenges keep their original nonce wire value. The client verifies every selected built-in AUTN before invoking any provider. The backend verifies AUTN in constant time at the MAC comparison. The freshness policy runs before the Digest response is computed. The authentication token values and secret key material are excluded from library errors. [RFC 3310 §§3.2–3.3](https://www.rfc-editor.org/rfc/rfc3310.html#section-3.2) · [RFC 4169 §§2.1 and 4.1](https://datatracker.ietf.org/doc/html/rfc4169#section-2.1)

For a callback, provide a copied challenge and a prepared Authorization template with username, realm, nonce, URI, algorithm, optional opaque and an empty response. Also provide the actual method and an independent credential data copy. The callback returns the 32-character lowercase hexadecimal response or an error. Accept the response only after full field validation. Both paths use the transmitted Request-URI, retain the input reference, restore strict routing and clear the former Via branch on success. A preflight or callback failure returns without a renewed reference or message edits. The sending owner remains responsible for creating the next transaction.

Inspect the request's existing authorization for the selected realm and role. A previous proof allows only an explicit stale challenge with a different nonce, bounded by the existing prepared request retry accounting. Sequence errors fail closed. Keep verification details encapsulated within the client and the approved backend.

## Risks / Trade-offs

- The application must persist sequence freshness across client construction and process restarts. A callback can implement the mobile credential store's freshness policy without exporting derived session keys. The client cannot roll back a provider's side effects if a later provider reports failure.
- Both versions use legacy MD5 as required by the approved compatibility profile. Native Go FIPS enforcement keeps the profile unavailable and bypasses providers.
- AKA client preparation is separate from network submission, so it can also work with application-held credentials without granting that callback ownership of the SIP request.
