## Context

The approved architecture places the package in `dialogevent`. The native event subscriber already owns dialog membership, timers, CSeq ordering, NOTIFY response submission and immutable snapshot commitment. The generic notifier already permits application-composed bodies. The Go adaptation for dialog-events requirement 6 removes the extra writable byte and allocation context.

## Goals / Non-Goals

Provide a package registration, subscriber, scoped candidate and committed per-branch document, lexical and typed parsing, body composition and application-controlled versioned view. The application owns authorization, disclosure, notification selection and outgoing version progression.

## Decisions

1. Register the `dialog` event with `application/dialog-info+xml`, server admission and fork support. Use the 3600-second all-dialog default and an explicit 600-second compatibility choice. Reuse generic Event ID, headers, exact bodyless package offer, refresh and removal. Expose branch inspection, release through Close and explicit Terminate with optional state reporting. Terminate records a terminal state for every live branch and cancels its pending work locally.
2. Keep the document and its source independent of the caller buffer. Validate the RFC document namespace, required metadata and fields, uint32 versions, and dialog ID uniqueness. Preserve ordered lexical elements, including unknown extensions, through the existing bounded XML profile. Root metadata and at most one dialog appear in status. Version stays on the separate Document.
3. For each admitted branch, present a parsed candidate in a distinct callback-scoped subscriber view and save the immutable Document using the native successful-write boundary. A non-2xx, failed write or stale transaction preserves the old value. Bodyless notifications retain the committed document. Unsupported or invalid nonempty bodies receive 488 with the package Accept value. Declaration, QName and media handling follow the existing lexical and SIP profiles.
4. Compose typed XML with an application-supplied entity, version, full or partial state, and ordered dialogs. A typed empty document uses full state. The generic notifier can carry either this body or an application-built document. Applications choose the full set after SUBSCRIBE, retain their dialog IDs and increment from zero on each subscription only for documents sent.
5. The standalone View is explicitly updated by the application after acceptance. It is scoped to one subscription branch, validates version progression, and merges by ID. Equal versions are idempotent. Higher partial gaps report that a full refresh is needed. A newer full document replaces the whole view. Applications may remove terminated entries and decide submission timing. Store bounded typed data. The separate current Document provides all received extension elements. A status lookup from a delayed state callback returns the latest accepted document for that branch. Applications correlating every accepted document can pair the receive candidate with its native transaction feedback.

## Public API details

```go
const Namespace = "urn:ietf:params:xml:ns:dialog-info"
const MediaType = "application/dialog-info+xml"

type Participant struct { Identity, Display, Target string }
type DialogInfo struct {
    ID, CallID, LocalTag, RemoteTag, Direction, State, Duration string
    Local, Remote Participant
}
type Position struct {
    State, Entity string
    Dialog DialogInfo
    Element *xmltree.Element
}
type Status struct { Position *Position }
type DocumentData struct {
    State, Entity string
    Version uint32
    Dialogs []DialogInfo
}

func ParseDocument(src []byte) (*Document, error)
func ParseStatus(src []byte) (Status, error)
func (*Document) Root() *xmltree.Element
func (*Document) Version() uint32
func (*Document) Data() DocumentData
func (*Document) Status() Status
func BuildBody(data DocumentData) (*sip.Body, error)

type ViewUpdate struct { Applied, RefreshNeeded bool }
func (*View) Apply(document *Document) (ViewUpdate, error)
func (*View) Version() (uint32, bool)
func (*View) Dialogs() []DialogInfo
func (*View) RemoveTerminated()

type PackageOptions struct { CompatibilityExpiry bool }
func Register(*event.Service, PackageOptions) error
func NewSubscriber(*event.Service, *sipforge.Dialog, SubscriberOptions) (*Subscriber, error)
func (*Subscriber) Info() event.SubscriberInfo
func (*Subscriber) InfoFor(sipforge.DialogKey) (event.SubscriberInfo, bool)
func (*Subscriber) Branches() []event.SubscriberInfo
func (*Subscriber) Status() Status
func (*Subscriber) StatusFor(sipforge.DialogKey) Status
func (*Subscriber) DocumentFor(sipforge.DialogKey) *Document
func (*Subscriber) PrepareSubscribe(event.SubscribeOptions) (*sipforge.SendContext, error)
func (*Subscriber) SendSubscribe(context.Context, *sipforge.SendContext, event.SubscribeSendOptions) error
func (*Subscriber) Terminate(report bool)
func (*Subscriber) Close()
```

SubscriberOptions has OmitEventID, Headers, OnState, OnTransaction, OnNotify, OnRenew and the native timing settings. Its callback signatures follow `presence.SubscriberOptions` with the dialogevent receiver and notification event. The notification event embeds `event.NotifyEvent` and carries `Document *Document`.

## Risks / Trade-offs

- The compatibility projection exposes one dialog even when the complete document has more. Applications can inspect the complete tree or apply the document to a separate coherent view.
- The lexical XML profile bounds every parse. Outgoing XML uses the RFC 4235 corrected `state`, `recipient` and `display` spellings. Additional received elements remain available in the raw tree. [RFC 4235 errata](https://www.rfc-editor.org/errata/rfc4235)

## Verification

Test a counted allocation, an adjacent nonzero guard and a following SIP frame. Inspect namespaces, escaped values, optional fields, version bounds, duplicate IDs, empty and multiple dialogs. Exercise generic notifier transmission with absent Accept, independent outgoing versions and stable IDs, partial-gap refresh indication, full replacement, rejection, callback ordering, zero-expiry and local close. Test two distinct accepted forked branches with independent documents and retained owned snapshots.
