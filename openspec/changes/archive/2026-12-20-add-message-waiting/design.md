## Context

The event service supplies native fork policy, subscriber grants, transaction response admission, server timers, confirmation order and terminal state. Presence uses a selected content format and dialog-event uses independent fork branches. Message waiting adds raw application payloads and last-prepared content.

## Goals / Non-Goals

Provide a 3600-second message-summary package, raw subscriber delivery, notifier body ownership and an endpoint fallback for valid unsolicited out-of-dialog notifications. Applications own mailbox interpretation, disclosure, summary composition and any mailbox retry policy.

## Decisions

1. Register message-summary with application/simple-message-summary, both roles and fork support. The constructor returns a native subscriber using an enforced bodyless package offer, generated Event ID unless omitted, and the granted interval on renewal. Unsent drafts can update the caller's preparation preference independently of automatic renewal and its callback interval. Callbacks receive the native message, choose their response and can inspect the exact branch.
2. An opt-in package dispatch flag lets a valid matching event token with no To tag and no associated subscription or transaction continue to downstream endpoint modules. Keep normal native processing for usage-routed NOTIFYs and in-dialog identity failures. An unsolicited notification creates no subscription or package-generated response.
3. Notifier creation uses shared Accept inspection. Absent Accept implies application/simple-message-summary. An offer excluding that representation fails initial creation with an application-visible 406. The notifier returns an error and leaves response ownership with the caller. The standard expiry is the initial default and cap. Accepted removal may complete bodyless when the peer offers no compatible representation.
4. An explicit prepare operation copies both the MIME type and exact counted bytes. The native application-media opt-in allows editable drafts with the supplied type before validating the applicable Accept on submission and after transmit hooks. A successful explicit preparation replaces remembered bytes per usage even if released unsent. BuildNotifyBody takes a retained immutable body snapshot without holding native locks. Current-state and explicit-without-new-content preparations use the latest remembered body. Applications must keep the remembered content eligible for default reuse.
5. Native initial acceptance leaves positive NOTIFY submission to the application. Fetch, positive refresh, removal and timeout use the native confirmation order. The zero-expiry action uses a terminal timeout NOTIFY. An installed refresh/timeout callback can own its confirmation and must supply timeout reason for terminal actions. When the latest offer excludes the remembered type, automatic confirmation and a terminal draft with inherited content can proceed bodyless. An accepted removal can carry an alternative type explicitly permitted by its offer. An explicitly supplied ineligible body stays in its draft and fails submission. Local termination follows the native reporting option.
6. The package does not interpret summaries. Acceptance includes application-authored group summary, bare mailbox URI, exact CRLF and count cap/saturation examples. Application-selected optional message fields appear only after initial sync and only for newly reported messages. The replacement application fixture removes these details before default confirmation and expiry.

## Public API details

```go
const MediaType = "application/simple-message-summary"

func Register(*event.Service) error
func NewSubscriber(*event.Service, *sipforge.Dialog, SubscriberOptions) (*event.Subscriber, error)

type Content struct { MediaType sip.MediaType; Bytes []byte }
type NotifyOptions struct {
    State event.State
    StateName, Reason string
    Headers []sip.Header
    Content *Content
}

func NewNotifier(*event.Service, *sipforge.Dialog, *sipforge.ReceiveContext, *sipforge.Transaction, NotifierOptions) (*Notifier, error)
func (*Notifier) Info() event.NotifierInfo
func (*Notifier) RespondSubscribe(context.Context, event.SubscribeResponse) error
func (*Notifier) PrepareNotify(NotifyOptions) (*sipforge.SendContext, error)
func (*Notifier) SendNotify(context.Context, *sipforge.SendContext, event.NotifySendOptions) error
func (*Notifier) SetTimeout(time.Duration) error
func (*Notifier) Terminate(report bool)
func (*Notifier) Close()
```

SubscriberOptions includes the native callbacks and applicable timing fields, OmitEventID and Headers. NotifierOptions uses MWI receiver callbacks analogous to presence and the native notification send settings. AdmissionError exposes StatusCode and wraps the underlying cause.

## Verification

Use loopback first/early notifications, malformed raw content, alternate MIME, bodyless, rejected final, unset callback, unsolicited downstream dispatch, independent branch counts across all three packages, 200-positive then independent NOTIFY, default and delegated confirmation and expiry, stored content after unsent preparation, a replaced unsupported draft, exact wire body and terminal no-expires framing.
