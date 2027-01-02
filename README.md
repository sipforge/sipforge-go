# SipForge

[![CI](https://github.com/sipforge/sipforge-go/actions/workflows/ci.yml/badge.svg)](https://github.com/sipforge/sipforge-go/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/sipforge/sipforge-go.svg)](https://pkg.go.dev/github.com/sipforge/sipforge-go)
[![MIT License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

SipForge is an independent SIP signaling library for Go. The development branch
targets Go 1.26 or later and uses shared buffers with explicit ownership. The
project is licensed under MIT.
See the [architecture](docs/architecture.md) and [license](LICENSE).

The Go module is `github.com/sipforge/sipforge-go`. Its root package is
`sipforge`.

## Installation

Use Go 1.26.0 or later to build the development branch. The first published
release candidate, `v0.1.0-rc.1`, requires Go 1.25.0 or later and is
intended for application integration and interoperability testing. The API
may change before v1.0.0.

```sh
go get github.com/sipforge/sipforge-go@v0.1.0-rc.1
```

Optional structured logging adapters are independently distributed Go modules.
Install the adapter your application uses:

```sh
go get github.com/sipforge/sipforge-go/logging/zap@v0.1.0-rc.1
go get github.com/sipforge/sipforge-go/logging/zerolog@v0.1.0-rc.1
```

If `go get` reports that the already downloaded core module does not contain
an adapter package, download the adapter module explicitly and retry its
`go get` command. For example:

```sh
go mod download github.com/sipforge/sipforge-go/logging/zap@v0.1.0-rc.1
go get github.com/sipforge/sipforge-go/logging/zap@v0.1.0-rc.1
```

See the [changelog](CHANGELOG.md) and [GitHub releases](https://github.com/sipforge/sipforge-go/releases)
for release details.

## SIP URI codec

The standalone [`sip` package](sip/sip_uri.go) provides `SIPURI` for SIP and
SIPS URIs. `ParseSIPURI` borrows the supplied bytes. Use `Clone` to keep an
independent URI before reusing that storage. `WriteToBuffer` returns the
number of bytes written and supports both utility contexts and SIP protocol
fields.

`ParseURI` also handles telephone and opaque URI schemes and name-address
wrappers. Use `Kind` to distinguish the forms and `Underlying` to access a
wrapper's child.

## SIP messages

`sip.Parse` reads one selected SIP message from a byte slice. The returned
message borrows those bytes. Use `Parser.Parse` with reusable `Scratch` for
repeated parsing, or `Message.Clone` to retain an independent message.

For stream input, use `FrameLength` after skipping any leading CRLF pairs.
For a complete datagram, use `DatagramMessageLength`. Pass the selected prefix
to the parser and keep any unconsumed stream bytes for the next frame.

`NewRequest` and `NewResponse` construct messages. Headers retain wire order,
and binary bodies retain all octets. Use `RequiredCapacity` to size a buffer
and send only the prefix counted by `WriteToBuffer`.

Use `Body.Multipart` to inspect the ordered parts of a received MIME entity.
The returned entity retains the original bytes and transfer encoding. Use
`NewMultipart` and `NewMultipartPart` to build an entity, then attach it with
`Message.SetBody(multipart.Body())`.

## Endpoints

The [`endpoint` package](endpoint/endpoint.go) defines the endpoint and
its integration handles. Create an endpoint with `sipforge.NewEndpoint`
and `sipforge.Config`. Both refer to the same API as `endpoint.NewEndpoint`
and `endpoint.Config`. Supply custom header parsers in the configuration.
`RegisterModule` loads and starts each module before publishing it. Call
`Endpoint.Close` to drain work and run shutdown hooks.

Use the domain packages directly for standalone types and operations.
The root package retains its aliases for existing callers. The
[architecture](docs/architecture.md#package-responsibilities) lists
the owner of each capability.

`Endpoint.NewRequest` and `Endpoint.NewResponse` prepare owned messages for
delivery. The returned `SendContext` exposes an editable message until
submission. Release an unsent context when finished, or use `Retain` for
a separate handle to the same message.

`Endpoint.StartLoopTransport` registers an in-memory datagram transport.
Pass a zero `netip.AddrPort` to `Transport.Send` for local delivery. Fill the
Via of a prepared request before this explicit send. A rejected submission
leaves the send context available for editing or release. Acceptance consumes
the submitted reference. The loop reflects messages inline by default and
supports configured delays, discard and simulated failure.

The `transport` package provides UDP options, publication, stream framing
and TLS policy. Pass `transport.UDPOptions` when starting or attaching a
datagram socket and use `transport.NewTLSClientPolicy` for outgoing TLS.

`Endpoint.StartUDP` binds a UDP transport. `Endpoint.AttachUDP` takes
ownership of an existing bound socket on success. A retained transport
remains usable through graceful withdrawal while the endpoint is live.
Receive hooks can use `HoldFrame` to keep the read-only SIP frame or
`Clone` to own an independent receive context for later dispatch.

`Transport.PauseUDP` suspends SIP traffic and either retains or closes the
bound socket. Use `WithPausedUDP` for direct datagram I/O on a retained socket.
`RestartUDP` resumes on that socket, binds a new one, or adopts a supplied
bound socket. A retained restart preserves the published address by default.
Supply the published endpoint through `UDPOptions.Published` on attachment and
`UDPRestartOptions.Published` when replacing it on restart. Outgoing requests
use that publication as the default Via sent-by while packets use the bound socket.

`Endpoint.StartTCP` returns a `*transport.TCPListener`. Its actual bind and
SIP publication are available separately. `Endpoint.AcquireTCP` returns an owned connection
handle that may still be establishing. Release it after use. `Transport.Send`
queues a message on the selected TCP stream and reports the result through its
completion callback. `Transport.StreamInfo` exposes the direction, observed
peer, connection state and terminal cause.

`Endpoint.StartTLS` returns a `*transport.TLSListener` and registers its
outgoing factory.
`NewTLSClientPolicy` configures trust roots, the expected service identity,
SNI, client credentials and an optional verification callback. Reuse the same
policy with `AcquireTLS` to share eligible connections. SIP sends admitted
during negotiation wait for local verification. An established idle TLS
stream can complete sends inline. `Transport.TLSInfo` returns a detached
snapshot of the local negotiation and verification result.

### SIP over WebSocket

Use `Endpoint.StartWS` and `Endpoint.StartWSS` for dedicated WebSocket
listeners. Supply a certificate through `WSSListenerOptions.Server` and
configure `Path` and allowed browser origins on the listener as needed.
The listener owns its port and can close independently of established
connections. The endpoint closes its upgraded connections on shutdown.

Use `Endpoint.AcquireWebSocket` with a `ws://` or `wss://` URL to select an
explicit next hop. The URL can include an HTTP path and query. Pass the
returned transport in the send options and release the acquired handle
when finished. The SIP Request-URI can identify a different host.
No local listener is needed to open outbound connections.

For automatic routing use `sip:edge.example;transport=ws` or
`sips:edge.example;transport=ws`. Configure the request path in
`Config.WebSocket` when the peer uses a path other than `/`. Configured
DNS queries `_sip._ws` or `_sips._ws` for a named target without an
explicit port. The fallback ports are 80 and 443 respectively.
A SIP URI with `transport=wss` is rejected. WSS verifies the WebSocket
service identity before upgrading the connection.

Both roles negotiate the `sip` subprotocol and exchange text and
binary SIP messages. A structured reply uses the connection that
received its request. For a raw reply pass that connection explicitly.
An application can retain an incoming transport to send a new request
back to the browser. Release the handle when finished and handle
disconnection as a transport failure. See the [RFC 7118 design](openspec/changes/archive/2027-01-02-add-sip-websocket-transport/design.md)
and [third-party notices](THIRD_PARTY_NOTICES.md).


## Routing

Use [`routing.DestinationForURI`](routing/request.go) to get the next hop from a
bare SIP or SIPS URI. `routing.InspectRequest` and `routing.PlanRequest` calculate
request routes without editing the SIP message. `routing.ResponseTarget`
selects the response host from the top Via and a transport type. The
[`transport` package](transport/type.go) supplies those types and their metadata.

`SendContext.InspectRequestRoute` calculates the next hop from the
current Request-URI and Route set. `PrepareRequestRoute` applies strict
routing when needed. Use `RestoreRequestRoute` to undo that edit while the
routing values are intact. The returned target owns its destination and
reference hosts and carries any mandatory SIPS transport requirement.

On network ingress, the parsed top Via exposes the observed IP and fills
a requested bare `rport`. The original frame remains available through
`FrameBytes`. `ReceiveContext.ResponseRoute` returns the independent
host candidate and the immediate peer when available. Use
`WithResponseTransport` to send on the eligible incoming flow within the
receive scope.

`transport.LookupType` resolves a Via transport token.
`routing.ResolvePlatform` returns numeric and platform lookup candidates.
Use `routing.ResolveDNS` with a configured resolver and a caller-owned
context for SIP service and address discovery. Both use a numeric address
directly when one is supplied.

`Endpoint.Locate` converts a route target into owned socket candidates.
Numeric addresses and platform address lookups complete inline.
`SetLocationProvider` installs an endpoint-local resolver that can complete
inline or later, including for numeric targets. Passing nil restores the
built-in resolver when location is idle.

`Endpoint.SendRequest` sends a prepared request without a transaction. It
selects the next hop, fills the top Via and transfers the submitted reference
on acceptance. The completion can permit another candidate after a local
failure. `SendResponse` and `Respond` use the received request's route.
`SendRaw` and `SendRawURI` transmit counted bytes directly through the
network transport without the structured SIP transmit hooks.

## Transactions

The [`transaction` package](transaction/) owns live SIP transaction matching,
event ordering and protocol deadlines. Use `transaction.WireKey` on a
parsed message or call `ReceiveContext.TransactionKey` during dispatch.
The resulting key can outlive the frame. Use `transaction.DefaultTimers`
to configure the endpoint and `transaction.Info` for snapshots.

`Config.EnableTransactions` installs the ordinary transaction receive stage.
Earlier observers can use negative module priority. Unmatched requests continue
through module traversal. `FindTransaction` acquires a live handle. Release it
after use. A retained handle can read the final state after registry removal.

`Transaction.SendRequest` sends a prepared non-INVITE request on a selected
transport. `Transaction.SendResponse` uses the route captured from the initial
request. On acceptance each send transfers one prepared reference. The transaction handles retransmissions, timers and duplicate suppression.
The endpoint delivers ordered events to the transaction owner. `Config.TransactionTimers` configures startup
values. `SetTransactionTimers` updates the profile for new transactions.

`Endpoint.RespondStateful` constructs and submits an ordinary server final.
It can expose the server transaction during a protected callback.
`Endpoint.SendStatefulRequest` locates and submits a prepared request and
delivers one terminal result. With failover enabled, eligible UDP attempts
can follow alternate peers using a new Via branch. An optional
`PendingTransportReport` provides scoped access to the current transport.
`Endpoint.StartClientTransaction` returns an owned transaction and delivers
its regular state events.

`Endpoint.NewInviteClientTransaction` registers an unsent INVITE.
`Transaction.SendInvite` submits it on a selected transport. The transaction
handles INVITE retransmission, response delivery and non-success ACK.
Successful responses reach the owner throughout the original Timer M window.
`Endpoint.NewInviteServerTransaction` registers the incoming INVITE.
Feed the request and use `Transaction.SendInviteResponse` to submit responses
on its captured route. The default profile sends 100 Trying. The transaction
handles failure replay and ACK matching, and delivers successful ACKs to
the owner. The owner supplies further successful responses.

`Transaction.PrepareCancel` copies an INVITE into an independently owned,
unsent CANCEL. `Transaction.StartCancel` sends it through a separate
transaction on the original flow after a provisional response. The INVITE
still waits for its own final. On the server, `Endpoint.RespondToCancel`
answers the incoming CANCEL and sends 487 for a matching pending INVITE.
A server can mark an in-dialog modification executed before cancellation.

## Dialogs

The [`dialog` package](dialog/) owns branch state, sequences and route sets.
`dialog.KeyFromMessage` reads an incoming identity. Use
`dialog.RecordRoutes` for the received route order or
`dialog.ClientRouteSet` for the reversed client route set.

`Endpoint.NewClientDialog` prepares an initial dialog identity. Use
`Dialog.PrepareInvite` and `Dialog.NewInviteTransaction` before `SendInvite`.
Matching responses establish early and confirmed branches. A fork handler
can retain a distinct branch with `Dialog.Fork`. On the server,
`Endpoint.NewServerDialog` associates the incoming INVITE and transaction.
`Dialog.PrepareInviteResponse` prepares the tagged response with the dialog
Contact and original Record-Route fields.

For subsequent requests, `Dialog.PrepareRequest` uses the branch's parties,
target and routes. `Dialog.SendRequest` associates the client transaction
and advances the local CSeq on admission. Use `Dialog.PrepareSuccessACK`
and `Dialog.SendSuccessACK` to acknowledge a particular successful INVITE
branch. `Dialog.AddUsage` registers ordered request and transaction handlers.
Release usage registrations when they no longer need to keep the dialog live.
The dialog can store remote capabilities and select a UDP socket and an
associated Via sent-by address for later submissions.

`Endpoint.PrepareForwardRequest` creates an owned proxy request copy with a
staged Via branch and adjusted Max-Forwards. Use `ErrForwardHopLimit` to
handle an exhausted budget before sending. `Endpoint.PrepareForwardResponse`
removes the first logical Via and returns the next hop when one remains.
For stateful forwarding, bind the original server transaction during request
preparation and call `Endpoint.SendForwardResponse` from the matched client
transaction's response callback. It uses the original server response route.

## Registration

Create a client with [`registration.NewClient`](registration/config.go) and an
existing endpoint. The client owns the registrar address, registration
identities and Contact configuration. Prepare queries, updates and removals
with `Client.PrepareRegister` and submit them through `Client.Send` with
`registration.SendOptions`. Use the operation callbacks to observe received
final responses and completion. The client can renew Digest credentials or
correct a requested interval after 423. If a challenge handler delegates a
decision to another goroutine, wait for `registration.Challenge.Ready` before
calling `Resume` or `Abandon`. A reserved deregistration remains available
after local destruction.

Successful registration reports the returned Contacts, the client's matched
bindings, and the shortest confirmed positive grant. Set `AutoRefresh` on
the send options and keep its context live to renew confirmed bindings
automatically. Use `Info` to check the scheduled delay. The completion
response exposes received Service-Route fields for application routing policy.
Call `Destroy` when the client is no longer needed to release its local state.

Use `SetUDPTransport` to select the client's default UDP socket and
`SetViaSentBy` to override the advertised address for a specific transport.
`LastTransport` reports value metadata, and `ReleaseLastTransport` drops the
client's separate report hold. `registration.Result.ViaReceived` and `ViaRPort`
report the registrar's observed address and port for the response. Publication,
Via overrides and Contact remain under application control.

## Authentication

The [`auth` package](auth/) provides standalone Digest, AKA and Bearer
operations. Use `auth.NewRequest(message)` for a caller-owned SIP request and
keep the same binding across challenges to track stale renewals. Call
`auth.DigestClient.Prepare` with that binding and the received challenge. When
sending the authenticated retry, increment CSeq, preserve Call-ID and supply
a fresh Via branch for the new transaction. Use
`auth.DigestServer.AttachChallenge` and `Verify` with SIP messages to attach
offers and check credentials without starting an endpoint.

Pass an `*auth.DigestClient` to registration and subscription options, and
`auth.DigestClientOptions` to publication options. Use
`SendContext.PrepareDigest` to renew a prepared endpoint request. The operation
uses the transmitted target, restores a prepared strict route for the next
send and returns an additional owned reference. Use
`SendContext.PrepareInitialDigest` for explicitly enabled initial credentials.
The default policy enables SHA-256 and SHA-512-256. MD5 compatibility is
explicit and independent of TLS configuration.

`SendContext.HandleDigestChallenge` lets an application defer a 401 or 407.
Retain the prepared request and clone the response during the callback.
After installing credentials in the provided `auth.DigestClient`, call
`Resume` to submit the renewed request through its sending owner, or call
`Abandon` to finish without sending.

The endpoint's `DigestServer` appends challenges to prepared responses and verifies a
selected proof through a synchronous credential lookup. The result includes
a suggested SIP status and metadata for the application's nonce, URI and
authorization policies.

Construct a Bearer client with `auth.NewBearerClient`. Apply its configured
credential to an initial REGISTER with `SendContext.PrepareInitialBearer`.
`sip.NewBearerHeader` constructs the field in either authorization role.
Digest renewal reports an unsupported scheme for a Bearer-only challenge.

Construct a mobile SIP client with `auth.NewAKAClient` and apply a challenge
with `SendContext.PrepareAKA`. Supply a mobile sequence policy with built-in
MILENAGE credentials or a response callback for application-backed credentials.

See the [compiled Go examples](example_test.go) for endpoint
transactions and dialogs, registration and initial Digest authorization.

## Session descriptions

The `invite` package inspects full SDP in application/sdp and multipart/mixed
SIP bodies. `InspectDescription` returns an owned Pion SDP description when it
finds a single session description, nil for absence, and an error for invalid
or ambiguous content. Create an outbound entity with `NewDescriptionBody` or
`NewMixedDescriptionBody`. Additional parts can be appended to the mixed body
after its SDP part.

`InspectICE` reads each media section's effective credentials, candidates and
explicit completion marker from full SDP. Use `PrepareICEAnswer` to apply ICE
fallback to an owned copy of an answer and `InspectICEExchange` to check which
sections negotiated ICE. `CompareICEGenerations` compares successive full
descriptions from one sender. The application supplies the candidate data and
runs the ICE agent.

Use `PrepareTrickleICE` with `TrickleICEHalf` to include the application's
initial candidates or with `TrickleICEFull` to start before candidates are
available. Use `Service.AdvertiseTrickleICE` to advertise endpoint support
and `SessionOptions.TrickleICE` to select the session's option policy.
`SessionOptions.RecvInfo` and `Session.SetRecvInfo` declare local package
willingness. A nil list omits the announcement and an empty list withdraws
willingness explicitly. `Session.TrickleInfo` and `Session.TrickleInfoFor`
report SIP option evidence and both directions of willingness separately.

To send application INFO in an INVITE dialog, call `Session.PrepareInfo`,
set the request's headers and counted body, and submit it with
`Session.SendInfo`. The sender receives one final transaction result.
`SessionOptions.OnInfo` can read an incoming request and return its final
status.

Use `Session.QueueTrickle` to report candidate additions for media in the
current local ICE generation. `Session.CanTrickle` reports whether a
specific branch is ready to send. `SessionOptions.OnTrickle` receives
ordered remote candidate additions and completion. SipForge sends cumulative
reports and keeps prior candidates in subsequent full SDP for the same
generation. The application still gathers candidates and runs ICE.

## INVITE sessions

Register `invite.NewService` once per endpoint. Use `NewClient` with an
initial client dialog, or use `NewServer` in the incoming INVITE handler.
`VerifyInvite` checks required options and content and can prepare an unsent
rejection. The application owns the decision to transmit it. Use the same
content language preferences in verification and server session creation.

Initial sessions publish signaling states and owned SDP snapshots through
optional callbacks. Provide a late answer with `SetAnswer`, or signal refusal
with `RejectOffer`. Set `OnACK` to prepare and submit the successful dialog
ACK explicitly. Release session handles when their owner no longer needs them.

Use `PrepareEnd` for local refusal, cancellation or BYE. A pending client
INVITE can defer CANCEL until the first provisional response, in which case
the operation returns a nil draft. For an explicit end, submit the returned
`End` or release it if unused. The session snapshot reports whether local
participation is active and records the local end cause separately from the
terminating transaction status. `OnEarlyFork` lets an application claim a
distinct early dialog while the originating session tracks unclaimed branches.

Set `OnRedirect` to consider temporary INVITE redirects. The session offers
eligible Contact targets by preference. The policy can follow a target, keep
or replace the called identity, skip, stop, or leave the decision pending
for `ResumeRedirect`.

On a confirmed session, use `PrepareReinvite` and `SendReinvite` to change
the media description. A nil offer solicits a remote offer to answer with
`SetAnswer`. For an incoming re-INVITE, `OnReinvite` selects manual response
handling or automatic success when the answer is staged. `LocalReinviteOffer`
can override the active description offered in response to a bodyless request.
`Descriptions` returns copies of the active pair while the proposed change is
pending. Use `PrepareCancelReinvite` and `SendCancelReinvite` to cancel the
modification and keep the established session.

Call `EnableReliableProgress` on the service to advertise 100rel and PRACK.
Set `Reliability` on the session and its verification options to support or
require reliable progress. The session sends PRACK on the matching dialog.
Use `SetAnswer` for a reliable offer in a provisional response or an offer
received in PRACK. Successful INVITE still has its own ACK.

Call `EnableUpdate` before opening sessions that use UPDATE. Once the peer
advertises UPDATE in Allow, use `PrepareUpdate` and `SendUpdate` to refresh
Contact or negotiate SDP on the current dialog. A nil offer keeps the request
bodyless. Early offered UPDATE also requires the reliable initial exchange and
matching PRACK. For received offers, use `SetAnswer`, and set `OnUpdate` to take
manual response control when needed. UPDATE uses its own transaction and can
finish while initial INVITE confirmation is still pending.

Call `EnableSessionTimers` before opening sessions that negotiate expiration.
It also enables UPDATE. Set `SessionOptions.SessionTimer` to supported,
required or local fallback policy. The default minimum is 90 seconds and
the default proposal is 1,800 seconds. A local refresher uses bodyless UPDATE
when the peer advertises it, or re-INVITE with the active local SDP otherwise.
`StopSessionTimers` cancels maintenance and keeps the dialog established.
An admitted refresh continues through its own response and ACK rules.

## SIP event packages

`event.NewService` registers an endpoint's SIP event framework. Register
each package with its default expiry, media types and notifier role.
Application admission can inspect initial SUBSCRIBE and decide how to
respond. The default uses the endpoint's transaction support for missing
or unsupported Event.

Create a subscriber with a dialog and a registered Event, then use
`PrepareSubscribe` to build an editable request. Preparation keeps the
Event ID stable and distinguishes omitted expiry from explicit zero.
`SendSubscribe` submits the request through the endpoint's native
transaction and transfers the submitted reference on acceptance. An
application can observe transaction results, select responses to matched
NOTIFY requests, and handle renewal through subscriber callbacks.

A package can enable multiple branches with `AllowForks`. Each branch
establishes its own target, routes and expiry from the subscription
exchange. `Branches` lists live branches, and `SubscribeOptions.Dialog`
selects the branch for refresh or expiry-zero unsubscription. Close the
subscriber when the application is finished with the usage.

Create a notifier with `NewNotifier` on a native server SUBSCRIBE dialog.
Supply a local GRUU for new dialogs. `RespondSubscribe` sends the initial
response, and `PrepareNotify` and `SendNotify` deliver the package state.
A confirmation staged from a refresh callback follows the successful
SUBSCRIBE response. The usage owns its timeout and leaves other dialog
users available after it terminates. A retained Go pointer keeps its state
and module data available for inspection.

## SIP event publication

Use `event.NewPublicationClient` for one event package and resource.
`PreparePublish` creates an editable initial, modifying, refreshing or
removing request. Add a package body for an initial or modifying request.
`SubmitPublish` distinguishes a started operation from one waiting in the
bounded FIFO. `SendPublish` returns the same rejection error. Acceptance
transfers the submitted reference. A rejection leaves the draft with the
caller. Conditional requests take the current usable SIP-ETag at dispatch.
Coordinate operations for the same resource across independent clients.

Set `AutoRefresh` to renew positive usable grants or select maintenance for a
specific draft with `PreparePublishWithOptions`. Completion distinguishes an
absent renewal interval from zero and preserves a received SIP final.
Configure credentials through the publication client's `DigestClient`.
`Close` cancels local renewal and queued work without sending a removal.

## Presence subscriptions

Register the presence package on an `event.Service` with `presence.Register`.
Create a `presence.Subscriber` or `presence.Notifier` on a supplied SIP dialog.
The subscriber offers PIDF followed by XPIDF. The default expiry is 3600
seconds, or 600 seconds with `CompatibilityExpiry`.

The notifier accepts the initial SUBSCRIBE separately from sending a NOTIFY.
`SetStatus` stores status for the next prepared notification. The subscriber's
`Status` returns the last accepted snapshot. During `OnNotify`, the callback's
subscriber view exposes the candidate and the prior subscription state. The
candidate becomes committed once the successful response is written.

## PIDF presence documents

Use `presence.BuildPIDF` to create a full presence body for an initial or
modifying PUBLISH. Preserve the IDs of retained tuples across replacements.
`presence.ParsePIDF` exposes the lexical document and borrows the input.
`presence.DecodePIDF` returns an owned document and typed values for the
first eight tuples. The raw document exposes all tuples, optional fields
and extension elements.

Use a tuple's `Rich` value to add a person and activity to typed PIDF.
`PIDFDocument.Rich` reads document-level rich presence even when the
document contains no tuples. Use `BuildXPIDF` or `ParseXPIDF` explicitly
for legacy peers. XPIDF follows the repository's counted XML profile,
which excludes document type declarations.

## Dialog event subscriptions

Use `dialogevent.Register` and `dialogevent.NewSubscriber` to subscribe
to dialog status. `StatusFor` projects the first dialog from a branch's
last accepted document. `DocumentFor` provides the version, all dialog
rows and a copy of the lexical tree. The scoped receiver in `OnNotify`
exposes the incoming document and the branch's prior subscription state.

Use one `dialogevent.View` per branch and apply documents after acceptance
to combine full and partial reports. `RefreshNeeded` indicates that a
partial version gap calls for a new SUBSCRIBE. Use Expires zero for
graceful unsubscription or `Terminate` to end the usage locally.

On the server side, use a generic `event.Notifier` with a body from
`dialogevent.BuildBody` or application-composed dialog-info XML. The
application chooses which dialogs to disclose and maintains each
subscription's outgoing version.

## Message waiting subscriptions

Register `message-summary` with `mwi.Register` and use
`mwi.NewSubscriber` on a SIP dialog. The native receive callback gets
the actual NOTIFY media type and raw body. Endpoint modules can handle
unsolicited out-of-dialog requests. The application owns interpretation
of summaries and the response to unsolicited requests.

Use `mwi.NewNotifier` to accept SUBSCRIBE and submit the initial
notification separately. `PrepareNotify` copies a supplied media type
and body and remembers them even if the draft is released. Default
confirmations reuse eligible remembered content. Applications providing
optional per-message details can replace the remembered body with a
fresh summary before the next default notification.

## Composition indications

Use `message.BuildCompositionXML` for standalone RFC 3994 XML or
`message.BuildCompositionBody` for a SIP body. `ParseComposition`
returns owned fields and preserves the activity time's offset and the
refresh value as decimal seconds. Set `HasMediaHint` to distinguish an
explicit empty hint from an omitted one. `WriteCompositionBody` renders
the body into caller storage and returns its byte count.

## SIP MESSAGE exchanges

Use `Endpoint.NewRequest` and `Endpoint.SendStatefulRequest` for an
independent MESSAGE. Use `Dialog.PrepareRequest` and `Dialog.SendRequest`
to associate MESSAGE with a confirmed dialog. A registered receive
module can inspect the SIP headers and counted body, and answer with
`Endpoint.RespondStateful`. Advertise support with `AddCapabilities`
for `sip.HeaderAllow`.

The application controls when to submit each request and how to interpret
Date, Expires and responses. A received 200 can confirm delivery to the
destination. A 202 confirms intermediary acceptance. A read receipt
requires a separate mechanism. For independent requests,
`StatefulRequestOptions.ValidateEncodedRequest` makes the complete
encoded request available for application size policy before any write.
On a dialog, `Module.EncodedRequest` can inspect `SendContext.EncodedBytes`.
Outside a media session the default limit is 1300 octets. Apply the
exceptions only with knowledge of congestion control across every hop
or at least 200 octets of margin against a known minimum route MTU.
[RFC 3428 §§4, 7–8](https://www.rfc-editor.org/rfc/rfc3428.html#section-4)

## REFER transfer reports

Use `transfer.Register` with an `event.Service` to enable REFER and its
implicit subscription. `Service.NewSubscriber` selects a fresh dialog for
a peer with a GRUU and supports explicit legacy reuse for other peers.
`PrepareRefer` takes the resource URI separately from the recipient. The
REFER transaction reports acceptance and `OnNotify` reports the status
of the action. `StatusFor` returns the last acknowledged report on a
branch. A refresh or removal uses the original REFER CSeq as its Event ID.

The server application authorizes the URI in `OnRefer`, accepts through
`Notifier.RespondRefer` and promptly sends a separate report. Use
`PrepareReport` for provisional or final status and `PrepareCurrent`
to repeat the last reported fragment. The application controls the action
and the original call throughout the subscription.

## INVITE with Replaces

Call `Endpoint.EnableReplaces` to advertise support and check incoming
Replaces field structure. For a valid INVITE, use `Endpoint.VerifyReplaces`
to obtain a suggested refusal status or a retained dialog. Release the
result with `ReplacesVerification.Release` when done. An ordinary INVITE
has neither a refusal status nor a selected dialog.

The application authorizes the replacement. Wait for successful write
confirmation of the new INVITE's 2xx before sending BYE on a confirmed
original or CANCEL on a locally initiated early original. A UAS also
waits for the original INVITE's ACK or timeout before sending its BYE.
`Dialog.ReplacesHeader` supplies the recipient's tag orientation.
An attended-transfer SIP URI can supply Replaces and Require through
`Endpoint.NewRequest` or the initial `Dialog.PrepareInvite`. Local
support for each required option is checked before transmission.

## SIP recording dialogs

Use `recording.Register` with an existing `invite.Service` to advertise
SIPREC and configure SRC invitation verification. `VerifySRC` can return an
owned 400 response for the caller to send or release. Label and metadata
requirements are independent. Use `RecognizeInvitation` to identify a peer
initiating as SRS.

Open the recording session independently with `Service.NewClient` or
`Service.NewServer`. The SRC sends a Pion SDP offer in INVITE or in the 2xx
to an offerless SRS. The SRS answers in the 2xx or ACK respectively. The
recording helpers add the role markers and compose SDP with counted XML as
`multipart/mixed`. Use `FindMetadata` for raw metadata and `MediaLabels`
to locate an offered SDP section by label. The application owns the
recording decision, media and metadata interpretation. Configure TLS on
the native transport for the deployment's authentication policy.

For an established recording dialog, use `PrepareRecordingUpdate` or
`PrepareRecordingReinvite` to send SDP, metadata or both. Configure
`VerifyOptions.Updates` to check recognized metadata before acceptance.
The accepted callback runs before the bodyless 200 for a metadata-only
UPDATE. With an SDP exchange it runs after the new SDP is active and
the update succeeds. Copy callback XML to retain it.

`ParseMetadata` reads recording mode and stream associations.
`PrepareSnapshotRequest` builds an SRS UPDATE without SDP. The SRC
responds to that request through the transaction and supplies its full
snapshot in a separate update. The application owns the current snapshot
and partial updates.

## Configured DNS

The `dns` package writes counted queries, decodes owned DNS packets and runs
configured UDP lookups. Start with `dns.DefaultSettings()`, supply numeric
`netip.AddrPort` peers in `Settings.Servers` and construct a resolver with
`dns.NewResolver`. A cache hit calls the completion inline. A cold submission
returns a `*dns.Query` and progresses automatically. Each handle cancels its
own subscription, even when several subscribers share an exchange.

Close the resolver from outside its callbacks to release its sockets.
`CloseWithNotification` delivers cancellation to outstanding subscribers.
Configured UDP lookups expose DNS response codes and truncated replies
separately. Resolver logging is opt-in and accepts the same backend adapters as
an endpoint. [Name resolution architecture](docs/architecture.md#name-resolution)

Pass a live resolver in `sipforge.Config.DNSResolver` to use configured DNS
for SIP hostnames. An installed location provider takes precedence, and
numeric targets resolve directly. With an explicit port, SIP location
looks up addresses for the host. With an omitted port, it selects the
transport's SRV service. Keep the resolver available until all endpoints
using it have closed, then close it separately.

`Resolver.ResolveService` adds SRV resolution with selectable address families
and base-domain fallback. It returns targets in priority order with the
advertised port, weight and usable addresses. A fully cached service request
completes inline. A pending `*dns.ServiceQuery` can cancel the aggregate without
canceling other subscriptions to its DNS exchanges.

## Structured logging

Logging is opt-in per endpoint. Select a backend in `Config.Logging` and
give it an output writer and a minimum level. Import either the
[`logging/zap` module](logging/zap) or the [`logging/zerolog` module](logging/zerolog)
and pass its `Backend()` to the endpoint. Applications own writer rotation,
buffering and flushing. The root module and zero configuration require no
logger or tracing dependency.

Both adapters emit JSON with UTC timestamps, typed fields and available
OpenTelemetry trace identifiers. For deferred work, the endpoint records
the span identifiers available at submission. Logging omits SIP credentials,
message bodies and peer identities. [Structured logging ADR](docs/adr/0003-structured-logging.md)

Set `Config.Logging.Level` to `LogDebug` to inspect routing decisions,
transaction timers, retransmissions, suppressed duplicates and dialog
state changes. The default level for a configured backend is `LogInfo`.
SipForge checks the configured level before preparing Debug snapshots
and checks the sink outside protocol locks before building event fields.

## Lexical XML

`xmltree.Parse` reads an exact-length UTF-8 slice and retains the original
names, attribute order, child order and reference spellings. Parsed fields
borrow the input. Call `Clone` to keep an independently editable subtree.
Use `MarshalTo` to write the tree into a counted destination, with an
optional XML declaration.

## Project documents

- [Implementation roadmap](docs/roadmap.md)
- [Handoff specifications](handoff/README.md)
- [Requirement coverage](docs/coverage.md)
- [Implementation progress](docs/progress.md)
- [Local performance investigation and load harness](docs/performance.md)
- [Engineering instructions](AGENTS.md)
- [Release procedure](docs/releasing.md)
