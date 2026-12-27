# Design

## Context

The endpoint already registers INVITE transactions, copies prepared messages and serializes transaction events. Dialog identity depends on three values and must outlive particular request and response buffers. [RFC 3261 §§12.1 and 13.2.2](https://www.rfc-editor.org/rfc/rfc3261.html#section-12.1) · [Verified erratum 4084](https://www.rfc-editor.org/rfc/inline-errata/rfc3261.html#section-13.2.2.4) · [RFC 6141 §4.9](https://www.rfc-editor.org/rfc/rfc6141.html#section-4.9)

## Goals / Non-Goals

Establish client and server dialog state from the ordinary initial INVITE exchange. In-dialog request submission, successful ACK, usage dispatch, target refresh and session lifetime have later changes. Legacy RFC 2543 null-tag compatibility is outside the ordinary branch profile. Such responses remain available to the INVITE transaction user without creating a tagged dialog.

## Decisions

```go
type DialogKey struct { CallID, LocalTag, RemoteTag string }
type DialogState uint8 // DialogInitial, DialogEarly, DialogConfirmed, DialogTerminated
type DialogInfo struct {
    Key DialogKey
    Role TransactionRole
    State DialogState
    Local, Remote, Contact sip.Header
    Target *sip.URI
    Routes []sip.Header
    NextLocalCSeq, RemoteCSeq uint32
    HasRemoteCSeq bool
}
type ClientDialogOptions struct {
    Local, Remote, Contact sip.Header
    LocalText, RemoteText, ContactText []byte
    Target *sip.URI
    TargetText []byte
    OnFork func(*Dialog, *ReceiveContext)
}
type ServerDialogOptions struct {
    Contact sip.Header
    ContactText []byte
}

func (e *Endpoint) NewClientDialog(options ClientDialogOptions) (*Dialog, error)
func (e *Endpoint) NewServerDialog(in *ReceiveContext, tx *Transaction, options ServerDialogOptions) (*Dialog, error)
func (e *Endpoint) FindDialog(key DialogKey) *Dialog
func (e *Endpoint) WithDialog(key DialogKey, use func(*Dialog)) bool
func (in *ReceiveContext) DialogKey() (DialogKey, error)
func (in *ReceiveContext) Dialog() *Dialog
func (tx *Transaction) Dialog() *Dialog
func (d *Dialog) Info() DialogInfo
func (d *Dialog) Retain() *Dialog
func (d *Dialog) Release()
func (d *Dialog) SetInitialRoutes(routes ...sip.Header) error
func (d *Dialog) PrepareInvite() (*SendContext, error)
func (d *Dialog) NewInviteTransaction(out *SendContext, owner TransactionHandler) (*Transaction, error)
func (d *Dialog) Fork(in *ReceiveContext) (*Dialog, error)
func (d *Dialog) PrepareInviteResponse(in *ReceiveContext, code int, reason string) (*SendContext, error)
```

Keep records in a bounded endpoint registry. `EndpointLimits.Dialogs` and `DialogBytes` use defaults of 1,024 records and 2 MiB of retained dialog data. Require enabled transactions at creation. Use the existing counted reference implementation with a registry index that does not retain an additional owning reference. Acquire lookup references under endpoint protection, release transaction holds outside that lock and retire registration on last release. Endpoint closing bars new lookup and mutation while existing handles can obtain independent snapshots. Each dialog is indexed by exact strings after obtaining both tags. Initial untagged clients count against registration limits and remain absent from the complete identity index.

Local and remote address header representations follow the perspective of the endpoint. Client creation accepts a local From and remote To, or their textual values. Server creation adopts the received To and From respectively. Each address or target must be an ordinary SIP or SIPS URI. Preserve Contact field and URI parameters. `Info` returns owned headers, target and normalized Route rows. Scoped lookup protects the borrow during its callback. The association accessors return owned handles. `ReceiveContext.Clone` keeps its existing independent message contract and omits the scoped association.

Use the existing initial INVITE client transaction for transmission. `NewInviteTransaction` associates an unsent dialog INVITE and retains the dialog. Validate Call-ID, party tags and initial CSeq before and after mutable transmit hooks. Save the original sequence separately from the next local sequence. When accepted, the initial INVITE advances the next sequence once and freezes initial-route changes. A matching response must have the original Call-ID, local From tag and INVITE CSeq in addition to the transaction identity. A valid response can update dialog state before the transaction user is notified. Preserve response delivery when dialog establishment cannot proceed, and report a local dialog admission error through the transaction owner event.

Ignore 100 for dialog state. For the first valid tagged 101–199 or 2xx, bind the original dialog to the remote tag and Contact. A later tagged response for the same branch can confirm it without resetting sequence state. Replace all routes on that first success and adopt its Contact. Retain the successful transaction behavior for repeated 2xx. Invoke `OnFork` for an applicable distinct successful branch outside locks. The callback borrows the original dialog and matched response and may call `Fork` to acquire the specific branch. A valid early fork can also be created from a matching tagged provisional supplied to the normal response callback. Independently index and retain each created branch for the pending original INVITE transaction. Retire still-early branches on a failed original INVITE or upon transaction cleanup after its response window. Confirmed branches remain discoverable while they have owners.

For UAS creation require a matching INVITE server transaction for an untagged initial request. Associate its receive scope and record and preserve a temporary caller hold. Use the endpoint's existing deterministic local response tag for that request, allowing the ordinary 100 and later CANCEL handling to share the same identity. Copy the full input Record-Route values for initial responses. Validate the post-hook establishment response fields against the dialog before transport admission. Publish early or confirmed state alongside the accepted server transaction response before its owner notification.

Track the registered server identity at the first feed so late association cannot select a different Call-ID, CSeq or From tag. A 100 preserves its wire To tag when one is present and does not determine the dialog's tag. For an attached dialog, the later CANCEL 200 and INVITE 487 use its local tag. Check the Contact scheme for outbound initial INVITE and establishing responses using the applicable wire route and request rules. Preserve local address defaults in the owned snapshot. [RFC 3261 §§8.2.6.2 and 12.1](https://www.rfc-editor.org/rfc/rfc3261.html#section-8.2.6.2) · [RFC 5630 §5.1.1.2](https://www.rfc-editor.org/rfc/rfc5630.html#section-5.1.1.2)

## Risks / Trade-offs

- Dialog state can be absent while the transaction delivers a malformed or out-of-profile response. The transaction user can handle the SIP outcome without an admitted dialog.
- Registration and updates reserve owned storage before changing a branch. Capacity denial preserves the prior identity and routes.
- A scoped association requires a live receive or transaction. Independently retained dialog handles and snapshots have their own lifetime.
