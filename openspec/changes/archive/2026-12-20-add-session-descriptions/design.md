# Design

## Context

The SIP layer owns counted messages and multipart syntax. This change introduces the approved `invite` package for full SDP entities. The same inspection path serves prepared messages and received message views and supplies the body portion of later INVITE verification.

## Goals / Non-Goals

Select unambiguous plain or mixed SDP, prepare appendable mixed bodies, and preserve the full description through the actual SIP wire. Invitation verification, negotiation, dialog state, provisional responses, and media policy remain with their owning changes.

## Decisions

```go
var ErrInvalidDescription error

func InspectDescription(message sipforge.MessageView) (*sdp.SessionDescription, error)
func NewDescriptionBody(description *sdp.SessionDescription) (*sip.Body, error)
func NewMixedDescriptionBody(description *sdp.SessionDescription, boundary []byte) (*sip.Multipart, error)
```

- A nil result with nil error indicates absence. Return an owned Pion description for the uniquely selected entity. Malformed or ambiguous SDP returns an inspectable `ErrInvalidDescription`. A present application/sdp Content-Type on a zero-length session entity also reports invalid SDP. Inspect the existing counted body and its media type and disposition without mutating the message or running application writers. Use the existing message representation for both built-in message views and editable messages. A custom message view may supply an owned message through its Clone method. [RFC 3261 §20.15](https://www.rfc-editor.org/rfc/rfc3261.html#section-20.15)
- Select plain application/sdp (including MIME parameters) when the entity disposition is session or absent. Select using the SIP disposition token so valid generic parameters, including bare extensions, leave the disposition unchanged. In multipart/mixed, inspect the parts using the existing MIME codec. Only application/sdp parts of session disposition or implicit session disposition can supply the description. Traverse mixed containers within the existing multipart nesting bound. Remember completed SDP-free constructed containers when their pointers recur at an equal or shallower depth. Require one eligible part and reject duplicates, even if they contain identical descriptions. Explicitly unrelated content remains available to other consumers. [RFC 3261 §25.1](https://www.rfc-editor.org/rfc/rfc3261.html#section-25.1)
- Use Pion for complete SDP parsing and serialization, check the presence of the mandatory full-document fields and the timing, attribute and media format grammar that Pion accepts permissively. Retain ordered session and media properties. A zero-media full description is distinct from an absent description. Validate an outbound application-supplied description before exposing its owned body. The mixed helper returns a normal `sip.Multipart` with its first part attached and allows subsequent parts through `AppendPart`. [RFC 5621 §§4.2 and 8.2–8.4](https://www.rfc-editor.org/rfc/rfc5621.html#section-4.2) · [RFC 8866 §§5 and 9](https://www.rfc-editor.org/rfc/rfc8866.html#section-9)
- Use the exact Pion SDP v3.0.20 required by the handoff and approved architecture. The isolated Go 1.25.0 resolution and build import graph require only the two runtime modules below. Verify the integrated graph and leave the module's `go 1.25.0` directive in place.

| Module | Version | Go directive | License | Purpose |
| --- | --- | --- | --- | --- |
| `github.com/pion/sdp/v3` | `v3.0.20` | 1.24.0 | MIT | Full SDP parser and serializer |
| `github.com/pion/randutil` | `v0.1.0` | 1.14 | MIT | Runtime transitive dependency of Pion SDP |
| `github.com/stretchr/testify` | `v1.12.1` | 1.17 | MIT | Upstream test module graph only |
| `go.yaml.in/yaml/v3` | `v3.0.5` | 1.16 | MIT and Apache-2.0 | Upstream test module graph only |

The direct and runtime transitive license texts and versioned module manifests are available upstream. The Go YAML module contains distinct MIT and Apache-2.0 covered files. No upstream test assertion framework or YAML package is imported into SipForge. [Pion SDP source license](https://github.com/pion/sdp/blob/v3.0.20/LICENSE) · [Randutil license](https://github.com/pion/randutil/blob/v0.1.0/LICENSE) · [Testify license](https://github.com/stretchr/testify/blob/v1.12.1/LICENSE) · [Go YAML license](https://github.com/yaml/go-yaml/blob/v3.0.5/LICENSE)

## Risks / Trade-offs

- The SDP parser can accept profiles outside the full-document contract. Validate the required fields at the entity boundary and preserve Pion's representations of attributes and media.
- An optional part can be unrelated without making the entire entity invalid. Content disposition selects the candidate before SDP parsing. No policy about unsupported required content is inferred by this helper.
- Changes 49 and 52 exercise actual session signaling roles. The present coverage evidence for full Pion interoperability is limited to serialized entity construction and inspection.
