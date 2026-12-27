# Design

## Context

The INVITE transaction sends ACK for an unsuccessful initial response before notifying its user. The session owns initial attempts, the primary dialog and successful ACK. The new policy may keep that session alive through a sequence of unsuccessful attempts.

## Goals / Non-Goals

Handle application-selected Contact targets from 302 for initial INVITE. Keep redirect policy separate from general location, automatic proxy recursion and in-dialog negotiation.

## Decisions

### Application policy

```go
type RedirectAction uint8 // RedirectStop (zero), RedirectFollow, RedirectFollowReplaceTo, RedirectSkip, RedirectDefer
type RedirectEvent struct {
    Target   *sip.URI
    Response sipforge.MessageView
}
type SessionOptions struct {
    // Existing fields, plus:
    OnRedirect func(*Session, RedirectEvent) RedirectAction
    RedirectLimit int
}
func (s *Session) ResumeRedirect(action RedirectAction) error
```

This callback owns its independent target and borrows the session. Its optional response is an independently owned, read-only snapshot of the SIP final that triggered this decision. Later decisions after asynchronous resumption can have no response. A default zero limit allows 64 total visited targets including the initial URI; a positive limit overrides the bounded queue. No policy means ordinary session failure. An invalid action is refused on resume. An invalid callback result stops the search. Stop reports a local cause 487, and exhaustion retains the last final cause and response. Deferral holds exactly one candidate until an explicit, definitive action and permits synchronous callbacks during resume.

### Target set and delivery

Use the SIP address codec to read expanded Contact rows and explicit quality in thousandths. Set omitted quality to the SIP default of 1. Treat unsupported schemes, wildcard, URI method or headers, zero expiry and invalid targets as ineligible. Prefer Contact expires over response Expires and check again before following a deferred or queued candidate. Require secure targets for a SIPS origination and require a compatible local Contact on a SIPS upgrade. Keep candidates and seen URIs apart from the callback-owned snapshot. Use protocol URI matching, stable quality order among unattempted targets and a shared session-wide set including the original logical Request-URI. Rank the newly eligible contacts of one response before retaining candidates under the limit. [RFC 3261 §§8.1.3.4 and 20.10](https://www.rfc-editor.org/rfc/rfc3261.html#section-8.1.3.4)

Prepare a new root dialog and independent INVITE using the previous untagged outbound template, same Call-ID, From identity and local tag, and next numeric CSeq. The prepared target changes to the chosen Contact. Normal following keeps the redirected request's called identity. Explicit replacement copies the bare Contact into To for this and subsequent ordinary attempts. Discard remote tag, prior Via, and previous authorization credentials. Preserve the logical Route set, local Contact, SDP and other safe caller fields. Restore a prepared strict Route in the template copy. Guard the redirected INVITE's routed identity and session body after mutable hooks. Use the original transport as routing preference, and retain an explicitly configured TLS policy only when its reference identity matches the new hop. The selected attempt uses that same policy for its subsequent requests. Replace the session's current attempt only after securing its next owners. A synchronous refusal restores its previous logical dialog and template before continuing. [RFC 3261 §21.3.3](https://www.rfc-editor.org/rfc/rfc3261.html#section-21.3.3)

### Settlement

After the first 302, detach the failed initial attempt without dropping the session's protocol ownership. Its underlying transaction continues the original failure ACK retention independently. Emit policy decisions through the per-session ordered callback lane. Only a selected candidate may enter route lookup or transaction setup. Release the lookup slot before delivery of the sequence continuation so a deferred failed search can advance at a one-slot limit. Reuse normal transaction callbacks and 2xx acknowledgement. Continue the queue after an ordinary candidate failure or bounded local routing failure. Invalidate the queue immediately on 2xx, global failure, endpoint shutdown, or local stop. The initial caller context applies to the submitted attempt. Bounded redirects use an independent context so a deferred decision does not depend on the initial write. Retain the selected attempt's context through pending stream delivery.

## Risks / Trade-offs

- A final can arrive during an asynchronous redirect write. Bind all callbacks and lookups to an immutable selection and attempt identity.
- SIP URI matching must exclude duplicate destinations without normalizing away routing-significant parameters.
