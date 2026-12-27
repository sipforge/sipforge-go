# Design

## Context

The Digest client already applies credentials to an editable prepared request and returns another reference. Endpoint admission transfers that reference on acceptance. Authentication handoff [32–33](../../../handoff/openspec/specs/sip-authentication/spec.md#L332) adds asynchronous application participation. The [approved send adaptation](../../../docs/go-requirements.md#unify-prepared-send-ownership) makes token consumption independent of message ownership.

## Goals / Non-Goals

- Notify an optional application handler and preserve synchronous preparation when it declines.
- Resume or abandon one accepted challenge with no retained frame, automatic worker or shared registry.
- Resubmit through the original sending owner's explicit callback. Keep registration-specific completion and business state for change 46.

## Decisions

Add these entry points to the existing authentication API.

```go
type DigestChallengeHandler func(*DigestClient, *DigestContinuation, *SendContext, MessageView) bool

type DigestContinuationOptions struct {
    Handler   DigestChallengeHandler
    Submit    func(*SendContext) error
    Abandoned func(status int)
}

func (client *DigestClient) HandleChallenge(owner context.Context, out *SendContext, challenge MessageView, opts DigestContinuationOptions) (*SendContext, error)
func (token *DigestContinuation) Resume(out *SendContext, challenge MessageView) error
func (token *DigestContinuation) Abandon() error
```

With a live owner context and applicable response, invoke the configured handler synchronously without holding a client or endpoint lock. It borrows the same request and response for the duration of the callback and can retain the request and clone the response. A missing or declining handler returns the existing `Prepare` result. Acceptance requires a sending function and returns `nil, nil`. Calls may use an accepted token after `HandleChallenge` returns.

The token binds the client, the original prepared send state and request identity, the owner's context and the response's status and ordered header bytes. Keep compact fingerprints without retaining receive storage. The caller supplies the retained request and unchanged response copy. Retaining a request does not permit changing the identity of the attempt being resumed. The token acquires no counted request reference. It spends its single shared admission atomically before validating the inputs, the owner context or a send outcome. Concurrent or copied aliases share the same admission. A zero, declined or spent token reports `ErrDigestContinuationUnavailable`. An accepted caller must eventually consume its token and release its own message references.

On resume, validate one correct request CSeq and room to increment it before Digest preparation. Prepare with the existing logic, then increase CSeq once in its original row and submit the second reference. Call-ID stays unchanged, and the sender starts a fresh request transaction with the cleared Via branch. These wire rules follow [RFC 3261 §22.2](https://www.rfc-editor.org/rfc/rfc3261.html#section-22.2) and [§8.1.1.7](https://www.rfc-editor.org/rfc/rfc3261.html#section-8.1.1.7). On rejection release the newly prepared reference. The caller keeps its original reference and any preparation already performed. On acceptance the sending owner owns the second reference and handles later results. The owner uses its context to cover shutdown or cancellation racing with submission. An optional abandonment callback receives the original response status after successful consumption and receives no prepared request.

## Risks / Trade-offs

The sending owner controls submission, so it must admit the request as a fresh transaction and honor the existing acceptance contract. References to the request and response do not gain concurrent read or edit rights. Explicitly document those rules and test the ownership boundaries using real endpoint submission and a local send rejection.
