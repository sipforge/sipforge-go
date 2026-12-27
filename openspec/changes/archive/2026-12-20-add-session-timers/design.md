# Design

## Context

The invite usage owns the exact initial INVITE, re-INVITE and UPDATE exchanges on each selected dialog. Endpoint transactions report admitted writes and matched responses. Dialog deadlines use the endpoint's bounded scheduler.

## Goals / Non-Goals

Implement the approved timer policy, negotiation, one-step interval correction, scheduling and teardown. Reuse normal transaction, SDP, ACK and BYE processing. Trickle-aware refresh SDP is within change 59.

## Decisions

### Policy and API

```go
type SessionTimerPolicy uint8
const (
    SessionTimerDisabled SessionTimerPolicy = iota
    SessionTimerSupported
    SessionTimerRequired
    SessionTimerFallback
)
type SessionRefresher uint8
const (
    SessionRefresherOpen SessionRefresher = iota
    SessionRefresherRequester
    SessionRefresherResponder
)
type SessionTimerOptions struct {
    Policy SessionTimerPolicy
    Minimum time.Duration
    Interval time.Duration
    Refresher SessionRefresher
}
// SessionOptions.SessionTimer, VerifyOptions.SessionTimer SessionTimerOptions
func (s *Service) EnableSessionTimers() error
func (s *Session) StopSessionTimers() error
```

Enabling timers also enables UPDATE on the service. Disabled is the zero policy. A zero minimum or interval selects 90 or 1800 seconds, respectively. Nonzero values must be representable as positive whole wire seconds, with a minimum of at least 90 seconds and an interval at least as large as the minimum. The initial refresher defaults to open. Supported and Required negotiate timers. Fallback also schedules local maintenance from the initial sent interval when successful negotiation omits Session-Expires. Required enforces peer support and keeps the existing successful INVITE ACK obligation.

Stop is idempotent and invalidates queued timer work. A transaction already admitted can settle and report the ordinary event. Subsequent responses cannot rearm the stopped session.

### Wire fields and negotiation

Parse exactly one Session-Expires or compact x, and one Min-SE where applicable, with decimal intervals and a single eligible refresher parameter. Requests from a supporting session advertise Supported timer except ACK. Initial INVITE and active refresh requests propose an interval and emit Min-SE. A Required session also emits Require timer on refresh requests. Standalone CANCEL carries support only.

VerifyInvite can prepare 421 with Require timer for a missing locally required capability and 420 with Unsupported timer when an incoming required extension cannot be honored. An initial server session can return an owned unsent 422 together with an interval error at first response preparation. The 422 carries the applicable minimum. Its submission follows normal INVITE failure behavior. For re-INVITE and UPDATE, reject invalid negotiation before delivering a competing media offer. On success, preserve a permissible proposal, or apply the configured proposal when none was supplied and the timer is being used. Honor an eligible explicit refresher. With a supporting requester and an open role, choose it by default. Only the responder is eligible with an unsupported requester. Include Require timer when the requester is selected or when a timer-supporting requester sees the responder selected. Min-SE applies only to failure 422 in responses.

An initial valid success with an omitted refresher selects the requester. An optional success with no Session-Expires disables expiration, including after a prior active timer. A malformed success retains media and ACK handling and leaves prior expiration intact without manufacturing a new interval. The local protocol error is observable through the session's transaction notification. Exact encoded fields are validated for owned requests and responses after application hooks. [RFC 4028 §§4–9 and verified errata](https://www.rfc-editor.org/rfc/inline-errata/rfc4028.html#section-4)

### Retry and correlation

Track initial 422 feedback with the Call-ID and at most one retry across that invitation. ACK the original failure, preserve logical routing, parties, SDP and Call-ID, create a fresh From tag and branch, keep To untagged and increase CSeq. Reuse the selected flow and policy, with correction before the new transaction. Rebind the session registry to the fresh dialog identity before emission, preserving independent settlement of older exact transactions. A second 422 is terminal. Stop, explicit end and CANCEL abandon pending timer correction. [RFC 4028 §7.3 and erratum 1681](https://www.rfc-editor.org/rfc/inline-errata/rfc4028.html#EID1681)

After establishment, keep the highest valid 422 feedback and incoming refresh Min-SE for the active dialog. Scope the effective minimum to that dialog and exclude pre-dialog feedback. When scheduled UPDATE receives applicable higher Min-SE, immediately prepare a single corrected UPDATE with a fresh branch and higher CSeq on the same dialog. The original expiry remains in force. An intervening completed negotiation supersedes scheduled correction. Preserve method-specific transaction events and silence repeated Confirmed notifications.

### Maintenance

Commit timer negotiation once from the first accepted actual wire response for an exact exchange. Measure receive or successful transmission from that event, even when ACK or application processing happens later. The INVITE server's replay and ACK lifecycle can begin at native admission. Its successful-write observer anchors negotiation after asynchronous transport completion and omits failed writes. Compare those timestamps on the current dialog across directions. A stale completion and a duplicate successful response cannot shift the timer. Interpret uac and uas relative to the transaction that negotiated it.

The active epoch stores the selected dialog, interval, selected side, deadline and cancellation. A local refresher starts at half the interval and remains subject to hard expiration until a qualifying success. Use a bodyless UPDATE when peer Allow says supported. Otherwise send an offered re-INVITE with the unchanged full active local Pion description. An admitted request uses the existing media rules and protocol deadlines. For a remote refresher, start expiry teardown at the interval minus the lesser of 32 seconds and one third of the interval. Use ordinary BYE and the existing terminal refresh handling to report cause 408 or 481 once, with the corresponding SIP Reason. Respect the initial UAS ACK gate and acknowledge successful re-INVITE independently. Release timers and queued work on session stop, branch replacement or disconnection. Tests supply a private controlled clock and scheduling callback.

## Risks / Trade-offs

- Initial 422 changes the local tag while retaining Call-ID. Registry publication and exact old-transaction cleanup must tolerate concurrent completion and shutdown.
- INVITE and UPDATE can cross in opposite directions. A later successful receive or transmission owns the deadline even if another callback finishes later.
- Shared timer capacity is finite. Scheduling and send failure must release retained references and surface the exact local cause.
