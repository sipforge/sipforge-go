# Design

## Context

The invite usage transmits and receives full Pion SDP in either INVITE role. The application owns the media policy and obtains per-side SDP on completion. SIP signaling transports candidate attributes supplied through those documents.

## Goals / Non-Goals

Provide a scoped ICE profile on full SDP with transparent SIP carriage. Scope ends at analysis, answer filtering and comparison between full descriptions from the same sender.

## Decisions

### Application surface

```go
type ICECredentials struct {
    UsernameFragment string
    Password string
}
type ICESection struct {
    MID string
    Credentials ICECredentials
    Candidates []string
    EndOfCandidates bool
    Mismatch bool
    Rejected bool
}
func (s ICESection) Enabled() bool
type ICEExchangeSection struct { Offer, Answer ICESection }
func (s ICEExchangeSection) Enabled() bool

func InspectICE(description *sdp.SessionDescription) ([]ICESection, error)
func PrepareICEAnswer(offer, answer *sdp.SessionDescription) (*sdp.SessionDescription, error)
func InspectICEExchange(offer, answer *sdp.SessionDescription) ([]ICEExchangeSection, error)
func CompareICEGenerations(previous, next *sdp.SessionDescription) ([]ICEGeneration, error)
// ICEGeneration values: ICEInactive, ICENew, ICEUnchanged, ICERestarted
```

These functions are opt-in application media operations and use the existing Pion document model. The same full descriptions pass through SIP offer preparation, answer staging and published session descriptions in either role. Callers pass the actual offer first, including delayed offers. Peek at preview descriptions only when the selected media application considers them useful. For committed media, use the session's active description copies.

### Scope, fallback and ownership

Inspect effective credentials using independent per-attribute precedence at the media scope over session defaults. A participating ICE section needs both valid attributes. Credentials are compared as case-sensitive values. Identical effective username fragments on active sections of one sender must have the same password. A rejected port-zero section or explicit mismatch is inactive. A candidate list can be empty or partial. An explicit media-level end-of-candidates marks that section complete, and a session-level property applies to all participating sections. Expose candidate attribute values through an owned slice while the Pion document retains every original SDP field. No credential values appear in errors. [RFC 8840 §8](https://www.rfc-editor.org/rfc/rfc8840.html#section-8)

Prepare an independently owned answer copy. If the offer has no ICE, omit ICE-only attributes across both scopes. For mixed media, strip ICE-only media attributes on non-ICE or rejected sections. When needed, move inherited answer credentials to the remaining applicable ICE media so session defaults do not activate another section. Preserve an explicit media mismatch marker for a section offered with ICE and omit its candidate data. Preserve unrelated SDP fields, including MID, default endpoints, RTCP multiplexing, order and application attributes. Respect existing media shape and timing checks. Application-provided documents negotiate agent capabilities, such as ice2. [RFC 8839 §§4.2.5 and 4.3.2–3](https://www.rfc-editor.org/rfc/rfc8839.html#section-4.3.2)

Inspect the paired documents to report ICE enabled only for corresponding sections with effective credentials and no explicit mismatch. A peer can decline ICE across all media. Marker-based fallback applies independently to each marked media. [RFC 8839 §4.3.3](https://www.rfc-editor.org/rfc/rfc8839.html#section-4.3.3)

### Generation comparison

Compare the previous and next descriptions from one sender. Use SDP m-line positions for stream continuity, and validate matching provided MIDs on retained active streams. Duplicate MIDs are ambiguous. A nil previous document or a newly enabled stream starts its first generation. Disabled media has no active generation. Retain the same generation when the effective pair stays the same regardless of scope. An accepted restart changes both effective credentials. A one-field change on a continuing stream is an error. Reuse of previous candidates is allowed. [RFC 3264 §8](https://www.rfc-editor.org/rfc/rfc3264.html#section-8) · [RFC 8839 §§4.4 and 5.4](https://www.rfc-editor.org/rfc/rfc8839.html#section-4.4)

## Risks / Trade-offs

- Session-level credential defaults must not unintentionally activate media whose offer declined ICE.
- An offerless exchange can put the offer on either SIP wire direction. Application comparison must use the actual descriptions and the same sender for restart.
- Candidate order and extension attributes belong to the full Pion document and may be significant to the application's ICE engine.
