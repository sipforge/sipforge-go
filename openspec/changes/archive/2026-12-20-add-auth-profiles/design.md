# Design

## Context

The SIP message codec distinguishes four authentication field roles. The Digest client consumes only its own typed offers. Handoff [35–37](../../../handoff/openspec/specs/sip-authentication/spec.md#L360) adds a named-parameter Bearer compatibility profile. The standardized token form is described separately in [RFC 8898 §2.1.3](https://www.rfc-editor.org/rfc/rfc8898.html#section-2.1.3) and [RFC 6750 §2.1](https://www.rfc-editor.org/rfc/rfc6750.html#section-2.1).

## Goals / Non-Goals

- Represent the three named Bearer values in both authorization roles and preserve challenge role when decoding a named Bearer offer.
- Prepare an initial REGISTER only when the caller enables this profile.
- Give Digest renewal a distinct unsupported-scheme result for a sole applicable Bearer challenge.
- Keep token acquisition, validation, transport and AKA backend integration outside this change.

## Decisions

The SIP codec provides these additions.

```go
type BearerField struct { Token, Username, Realm string }
func NewBearerHeader(kind HeaderType, field BearerField) (Header, error)
func (h Header) Bearer() (BearerField, bool)
```

Construction accepts Authorization and Proxy-Authorization, validates the three nonempty text values and serializes them in token, username, realm order as quoted parameters. It escapes quotes and backslashes and refuses invalid UTF-8 or control data in those values. Parsing recognizes named credentials and Bearer challenges using the existing four field roles. Challenge parameters can be absent or differ from the credential parameters. Keep field order and the original parsed value, including unfamiliar extensions with valid SIP quoted whitespace. Unsupported authorization wire forms, including the bare token form, remain opaque. Digest fields retain their existing representation. [RFC 3261 §25.1](https://www.rfc-editor.org/rfc/rfc3261.html#section-25.1)

The root package provides an immutable opted-in profile.

```go
type BearerCredential struct { Token, Username, Realm []byte }
type BearerClient struct { /* private */ }
func NewBearerClient(credential BearerCredential, initialAuthorization bool) (*BearerClient, error)
func (client *BearerClient) PrepareInitial(out *SendContext) error
```

The constructor validates and copies the input by building an owned origin field. The independent preparer supplies that stored field only for initial REGISTER with explicit enablement. A zero or disabled client leaves eligible prepared requests untouched. Enabled preparation requires REGISTER and replaces the first named origin field for the same realm, then removes any later matching rows. It appends the stored field when there is no match and preserves unrelated fields. It does not submit the request, transfer a reference or generate a proxy field. Its caller owns credential selection and transport.

`DigestClient.Prepare` uses the existing role and Digest offer order when Digest is present. On successful renewal, remove previous named Bearer credentials for the chosen role and exact realm so the renewed request carries the selected scheme. Keep unrelated roles, realms and opaque fields. If there are no applicable typed Digest offers and the supplied role has a Bearer offer, return `ErrDigestUnsupportedScheme` without modifying the request. Wrong-role offers remain inapplicable. The server verifier continues to select Digest fields only. [RFC 8898 §2.1.1](https://www.rfc-editor.org/rfc/rfc8898.html#section-2.1.1)

## Risks / Trade-offs

Bearer values are credentials. Keep them out of error text, default logs and fixtures that use real accounts. The preparer has no lookup or network behavior and therefore does not select destinations or apply transport policy.
