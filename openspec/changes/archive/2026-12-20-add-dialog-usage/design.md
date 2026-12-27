# Design

## Context

Existing dialog handles own identity, target, route and sequence snapshots. The endpoint already serializes each transaction and provides transactional transport admission. Use those boundaries to add in-dialog sends and receives. [RFC 3261 §§12.2 and 13.2.2.4](https://www.rfc-editor.org/rfc/rfc3261.html#section-12.2)

## Goals / Non-Goals

This change provides ordinary dialog requests, INVITE success ACK, usage callbacks, capability storage and UDP transport selection. Target refresh, session policy and proxy helpers remain separate. The SIP signaling owner supplies any body for offer/answer.

## Decisions

```go
type DialogRequestOptions struct {
    CSeq uint32
    HasCSeq bool
}
type DialogSendOptions struct {
    Transport *Transport
    Peer netip.AddrPort
    Client TransactionClientOptions
    Invite InviteClientOptions
}
type DialogUsageOptions struct {
    Priority int
    Receive func(*Dialog, *ReceiveContext) bool
    OnTransaction func(*Dialog, *Transaction, TransactionEvent)
}
type CapabilitySupport uint8 // CapabilityUnknown, CapabilitySupported, CapabilityUnsupported

func (d *Dialog) PrepareRequest(method sip.Method, options DialogRequestOptions) (*SendContext, error)
func (d *Dialog) SendRequest(ctx context.Context, out *SendContext, options DialogSendOptions, owner TransactionHandler) (*Transaction, error)
func (d *Dialog) PrepareSuccessACK(invite *Transaction) (*SendContext, error)
func (d *Dialog) SendSuccessACK(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, done func(*SendContext, TransportSendResult)) (TransportSendResult, bool, error)
func (d *Dialog) SetUDPTransport(transport *Transport) error
func (d *Dialog) SetViaSentBy(transport *Transport, address PublishedAddress) error
func (d *Dialog) AddUsage(options DialogUsageOptions) (*DialogUsage, error)
func (u *DialogUsage) Release()
func (d *Dialog) RemoteCapability(kind sip.HeaderType, value []byte) CapabilitySupport
func (d *Dialog) SetRemoteCapability(header sip.Header) error
func (d *Dialog) ClearRemoteCapability(kind sip.HeaderType) error
func (d *Dialog) UpdateRemoteCapabilities(message MessageView, strict bool) error
func (out *SendContext) Dialog() *Dialog
```

Prepare an ordinary request from a stable dialog snapshot for an early or confirmed branch. For the local sequence of a server-created dialog choose a valid initial number before its first ordinary submission. Preparation alone does not consume any sequence. Use the existing explicit transport and resolved peer interface. A nil transport uses the dialog's selected UDP socket when available. Run strict or loose routing and Via preparation through the existing transport path. Bind the chosen socket through a retained endpoint transport reference. The Via override identifies the transport and owns its address value. It is selected with the transport snapshot and does not change Contact. Clear the override with a nil transport and zero address.

Serialize outbound sequence claims with the dialog lock and one pending submission reservation. Register and attach the client transaction before wire submission. Replace the prepared number with the current local CSeq and verify identity before transport admission. Commit the sequence increase only under the successful transport admission guard. On pre-admission failure release a newly created transaction and the reservation and leave the prepared handle usable. On acceptance consume one reference before inline callbacks. `SendContext.Dialog` acquires an owned association for a caller. The application supplies transaction-user data through callback closures. Use the existing non-INVITE and INVITE state machines. An in-dialog INVITE has its own timers and ACK identity without reentering initial dialog establishment. Its responses do not replace the dialog route set.

Keep the counted original emitted INVITE replay available through its Accepted window when it is associated with a dialog. Prepare a successful ACK from that INVITE's CSeq and credential headers and the confirmed branch's target and route set. Use one fresh branch and allow the same prepared data to be regenerated on repeated successful responses. Submit directly through the selected endpoint transport and route, applying the bound socket and Via override when applicable. The dialog send protects the ACK parties, credentials and branch routing across transmit hooks. It checks the actual wire projection for strict routing and SIPS. INVITE session offer/answer and preparing ACK after a no-longer-retained transaction are separate concerns.

A registered usage keeps an owning dialog hold. Limit registrations per dialog using the endpoint's registration budget and assign stable priority order. Releasing a usage removes it from future snapshots and drops its hold. A callback runs outside endpoint locks and borrows its dialog and request or transaction only for that call. Preserve registered transaction notifications after receive handling stops. On a matching new ordinary request, register and claim a server transaction before exposing its Null state to usages. Advance remote CSeq before dispatch. Then deliver the initial request once through the normal server state machine. Respond through the transaction after Trying captures the route. An in-dialog INVITE starts its automatic 100 before user receive callbacks and defers the initial notifications to the transaction lane. With no usages, let endpoint modules handle ordinary requests after sequence validation and expose the scoped dialog association. Release the internal receive ownership after dispatch. Distinct actions on the same dialog serialize sequence and usage delivery without holding the endpoint lock while invoking user code.

Transaction matching runs before dialog dispatch. After it excludes matching retransmissions, equal remote CSeq on a separate transaction is delivered with unchanged sequence as the ordinary compatibility choice. Lower CSeq receives 500 outside usage receive dispatch and the existing server transaction machinery handles its duplicates. When creation of a required server transaction fails, consume the input and attempt a stateless final on the normal response route. Use 500 for lower CSeq and 503 for local overload after claiming an eligible CSeq. ACK does not register a new transaction or change remote sequence. Use the known successful INVITE server transaction for an eligible ACK where still retained. CANCEL remains in its separate transaction path.

Store independent typed remote capability values under the dialog byte budget and reuse the endpoint's existing list classification and ASCII folding. A strict update clears absent types and a non-strict update leaves them in place. Validate the new complete snapshot and charge before commit. Initialize the server record from the request's actual remote headers. Existing confirmed routes and non-refresh targets remain stable regardless of these updates.

## Risks / Trade-offs

- The SIP transaction controls retransmissions. Usages must return before depending on an event from their same receive lane. An immediate response on another usage-owned transaction returns a pre-admission busy error while the dialog lane is occupied. Responses that already queue on their transaction lane retain their normal acceptance behavior.
- Initial and in-dialog INVITE transactions keep independent identities across retries and forked responses. An ACK uses only the credentials of the exact accepted INVITE.
- A transport can become unavailable between binding and submission. Report the local error before transfer when possible and preserve the configured Contact.
