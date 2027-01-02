# SipForge architecture

**Approved by the maintainer.** This is the implementation baseline for an independent Go SIP signaling library under the repository's MIT license. It targets Go 1.26 or later, uses a single public `sip.Message` type and provides automatic progress without application polling. The [Go requirements](go-requirements.md) record the approved adaptations of the handoff.

[Implementation roadmap](roadmap.md) · [Requirement coverage](coverage.md) · [Go reuse review](stdlib.md) · [Shared buffers](adr/0001-shared-buffers.md) · [Concurrent execution and lifetime](adr/0002-poll-and-lifetime.md) · [Structured logging](adr/0003-structured-logging.md)

## Scope and priorities

Use the [functional baseline](../handoff/README.md) and its [standards index](../handoff/STANDARDS.md) under the conditions of each scenario. All 34 capabilities have a planned owner. Apply the Go requirements to the source scenarios, including exclusions for host-specific APIs. Preserve distinct standalone, endpoint, wire, role and compatibility contracts within that scope. An optional profile needs a decision before enabling it. Public standards constrain approved behavior without automatically adding other SIP features.

SipForge drives I/O and deadlines itself. The application registers handlers, enables transports, submits work and closes the endpoint. Independent calls on the same endpoint can progress concurrently. The [Go requirement mapping](coverage.md#automatic-progress) records how this changes the original polling contracts.

Optimize the ordinary receive path for high throughput with low retained memory. Parse directly on shared bytes, make retention explicit, bound work and storage, and measure both allocation traffic and the live set. Preserve independent copies where specified. Keep SIP state machines testable without a network or wall-clock sleeps.

The application owns account and authorization policy, routing decisions beyond the specified helpers, media negotiation policy, traversal results, recording media, event content where specified and the action behind a transfer. The library covers signaling, including the specified forwarding helpers. A registrar service, full proxy, B2BUA, RTP engine, ICE connectivity checks, STUN/TURN transactions and SIP Outbound flow maintenance are outside this baseline.

## Module and package boundaries

The Go implementation uses the root module `github.com/sipforge/sipforge-go`. The optional Zap and Zerolog logging adapters have their own nested modules under `logging/zap` and `logging/zerolog`. The root package is named `sipforge`.

### Go compatibility

The maintainer selected **Go 1.26.0** as the minimum for SIP WebSocket
support and the current development branch. Set the workspace, root and
adapter `go` directives together. The original release candidate targets
Go 1.25.0. The `coder/websocket` dependency declares Go 1.26. Verify the
resolved module graph and avoid a mandatory toolchain directive.

Use a current stable Go release for development and benchmarks. For production, use a patched release within the [Go support window](https://go.dev/doc/devel/release#policy). Verify source compatibility separately on the minimum series as described in the [roadmap](roadmap.md#go-compatibility-checks).

### Package responsibilities

[ADR 0005](adr/0005-endpoint-services.md) extends the approved domain
packages with endpoint services. Move live transport, transaction and
dialog operations to the respective owners. Use `signaling` for stateful
and stateless delivery, `forwarding` for forwarding policy, and `endpoint`
for composition, modules and dispatch. The root remains the entry point
for constructing and configuring endpoints. Private lifetime, scheduling,
network and frame services serve those owners. Keep dependency direction
acyclic and retain one commit point for joint transaction and dialog
admission. The [service roadmap](roadmap.md#endpoint-service-refactoring)
tracks the transition from the current responsibilities below.

[ADR 0004](adr/0004-domain-packages.md) establishes public domain packages
for the signaling stack. The root `sipforge` package exposes endpoint construction and the logging
adapter SPI. Package `endpoint` defines composition and lifecycle. The table records the
package responsibilities. See the [roadmap](roadmap.md#domain-package-refactoring)
for migration status.

| Package | Owns | Dependency direction |
| --- | --- | --- |
| `sipforge` | Construction entry point and public aliases | `endpoint` |
| `endpoint` | Endpoint, module dispatch, endpoint-owned forwarding, shared lifecycle and configuration | Composes the domain packages |
| `sip`, `dns` | SIP wire data and configured DNS, respectively | Shared internal codecs and diagnostics as applicable |
| `auth` | Digest, AKA and Bearer policy, credentials, clients and server verification | `sip` and internal helpers |
| `routing` | Request and response routing, next hops and SIP location policy | `sip`, `dns`, transport address types where needed |
| `forwarding` | Request projection, next Via extraction and response correlation | `sip`, `routing`, `transaction` and transport metadata |
| `signaling` | Candidate traversal, request promotion, failover, response selection and owned delivery contexts | `sip`, `routing`, `transaction` and `transport` |
| `transport` | Native listeners, UDP bindings, stream framing, transport metadata and publication | `sip` and internal I/O and logging |
| `transaction` | INVITE and non-INVITE registry, state, event order, protocol deadlines and derived messages | `sip`, `transport` and internal request helpers |
| `dialog` | Live branches, sequence and route state, usages, remote capabilities and replacement | `sip`, `transaction`, `routing` and internal request helpers |
| `registration` | REGISTER bindings, retry policy and renewal | Endpoint composition, `sip`, `auth`, `transaction`, `routing` and `transport` |
| `invite`, `event` | INVITE sessions and event usages, respectively | Endpoint composition and the signaling domains they consume |
| `xmltree` | Ordered lexical XML with borrowed nodes and explicit copies | Internal text helpers |
| `presence`, `dialogevent`, `mwi`, `message` | Package-specific state and documents or MESSAGE and composing indications | Event, endpoint, SIP and XML as applicable |
| `transfer`, `recording` | REFER and replacement, and recording signaling, respectively | Higher-level usage packages and the signaling domains they consume |
| `logging/zap`, `logging/zerolog` | Optional logging adapters | Endpoint logging SPI, one selected logger and the OpenTelemetry Trace API |
| `internal/*` | Private text, framing, logging, socket and other narrow implementation helpers | No imports back into their owner |

Extract types with the code that owns their invariants. Keep the existing
endpoint wiring until its owning change can replace it with explicit
construction or a narrow callback. Lower-level packages accept SIP data,
transport handles and owner-supplied operations. Dialog and registration
packages consume transaction results. A transaction can carry correlation
or invoke owner hooks without importing a dialog or registration type.
Endpoint-specific lifetime operations stay at their owning boundary.
Pure routing and auth logic can be used without creating an endpoint.

The transport package owns the live registration index, UDP socket
preparation and binding retirement, TLS policy, TCP and TLS listener
services, stream connection state and write lanes, and loop delivery
claims. The endpoint's `Transport` handle ties those services to SIP
sends, the resource budget, frame leases and application callbacks.
Transport and signaling admission share the endpoint lock.

The routing package owns location requests, provider and DNS result
delivery, route planning and prepared strict-route edits. The endpoint
supplies admission and diagnostic callbacks to the locator and checks
live transport pins before applying a route edit.

The `transaction` package owns wire identity, server response validation,
client response classification, CANCEL claims, the live registry, phase
and event ordering, timer generations and protocol deadlines. It
constructs derived CANCEL and non-success ACK messages. The endpoint
supplies scheduler access, send and receive references and owner callbacks.
One endpoint lock protects composite transaction and dialog admission.
The endpoint-facing transaction handle retains a domain transaction and
its lifetime resources.

The `dialog` package owns live branch admission and retirement, identity,
sequence reservations, route state, target refresh selection, Contact
generations, remote capabilities, usage selection, REFER history and
replacement eligibility. Endpoint adapters supply callback arguments and
retain transaction and dialog handles. The shared admission lock publishes
initial notifier dialogs and their transaction associations together.

Dialog message rules own successful ACK identity and envelope checks,
INVITE redirect and retry projection, target and Contact validation,
captured response construction and event header projection. The endpoint
keeps transport preparation, admission and resource handoff in its signaling
adapters. Receive-context key derivation and timer configuration call the
transaction package directly.

The `registration` package uses an internal endpoint capability for guarded
transaction admission, endpoint timers, draft ownership and pinned transport
references. It owns the REGISTER client and stores its draft data with the
prepared send. It uses domain wire operations directly. The root does not
import registration.

Logging adapters are separate modules so the default root client acquires no logging or tracing dependency. The root module must not import Zap, Zerolog or OpenTelemetry, including through internal helpers. Each adapter owns its selected logger and OpenTelemetry Trace API graph. The core exchanges only neutral configuration, typed fields and trace values through the adapter SPI. [ADR 0003](adr/0003-structured-logging.md) defines the isolation acceptance test and multi-module release obligation.

## Standard library reuse

The [requirement-level review](stdlib.md) maps each row of the coverage matrix to an implementation strategy. Start from the public Go API and the required observable result. Use slices for counted views, `netip.Addr` and `netip.AddrPort` for ordinary addresses, `time.Duration` for delays and `context.Context` for cancellation. Keep extra flow metadata alongside the address only for profiles that require it.

Use standard hash, HMAC and Base64 operations directly in their consumers. Omit a general-purpose integrity package. Keep any necessary bounded-output helper local until more than one caller needs it. Shared scanner code starts internal. For retained standalone operations, identify the callable API in the owning change. Keep host registration, socket ABI details and queue mechanics out of the public surface.

A capability name alone does not justify a Go package, wrapper or public type. Use existing primitives directly when their behavior matches. Add code only for a documented semantic, ownership or measured performance gap. The package table describes responsibilities. Keep helper code internal unless callers need an operation the standard API cannot supply.

| Area | Reuse first | SipForge responsibility |
| --- | --- | --- |
| Counted data and numbers | Slices, `bytes`, `strings`, `strconv` | Borrowed ranges, ASCII-only rules, checked prefix consumption, cursor and exact capacity contracts. Avoid conversions that allocate on the hot path. |
| Addresses and sockets | [net/netip](https://pkg.go.dev/net/netip), `net`, `os.Hostname` | SIP endpoint grammar, family, scope and flow preservation, bounded work and callback semantics. Preserve mapped addresses where identity matters. |
| TLS and integrity | `crypto/tls`, `crypto/x509`, `crypto/rand`, standard hash implementations, `crypto/hmac`, `encoding/base64` | Apply identity, algorithm and compatibility policies and bounded outputs. Use existing primitives for legacy profiles only where specified. |
| Deadlines and data structures | `context`, `time`, `container/heap`, `sync` | Deadline priority, bounded work, single delivery, cancellation and ownership of each occurrence. |
| MIME and XML | `mime`, `mime/multipart`, `encoding/xml` where their semantics fit | Keep received multipart raw spans and XML lexical references. Verify byte preservation, bounds and borrowing before using a decoding API. |

Compare a direct standard-library implementation against independent handoff fixtures first. A passing test can establish a requirement with no new exported API. Benchmark allocation-sensitive adaptations against that baseline. Keep byte-level framing and SIP-specific grammar under the codec's control.

### Go value and buffer conventions

Use the length of a slice as its accessible extent. All parsers, including URI, message, multipart, XML and dialog-info, accept a read-only slice with no spare capacity. Never read or write a trailing sentinel. Preserve zeros inside the supplied extent. Copies own their data. Borrowed ranges depend on live, stable input and any supplied scratch.

Return checked conversions with a consumed length and an error where needed. Report scanner failures at the offending cursor. Preserve prefix rules, overflow direction and fatal versus recoverable parsing errors. Represent optional TTL, expiry and deadlines with explicit presence. Preserve URI port-zero behavior, whole-second wire values and range checks before converting to machine-sized values. Keep the 32-entry header profile without preallocating every row to its maximum.

Freeze registrations per configured parser. Keep compact output settings local to the writer. Standalone parsing with that parser and endpoint parsing use the same aliases. Other endpoints and the default parser remain independent.

## Public API and ownership

Applications using `sipforge` receive parsed messages and submit structured requests or responses. Framing, parsing, sizing and serialization happen inside that path. Only standalone codec users need the byte-level API in `sip`.

These signatures and Go doc comments describe the proposed API. Configuration, transport, event and error types are abbreviated. For incoming messages, [choose how long to keep the data](#keeping-a-received-message) before handing work to another goroutine.

Use `New` for constructors that return a pointer to a newly created object, including endpoint methods such as `NewRequest` and `NewResponse`. Use nouns for types and accessors. Name other operations by their effect, such as `Parse`, `Clone`, `Retain` and `StartClientTransaction`.

### Standalone package sip

**SIP and SIPS URIs.** Use the concrete `sip.SIPURI` type for standalone parsing, construction, ownership and use in message values. Parsing borrows exact input. Construction, cloning, component snapshots and assignment own their data. Separate utility rendering and comparison contexts from protocol field rendering and equality. URI header equality accepts a field-specific comparison rule so the URI codec can apply a caller's header semantics without depending on message assembly.

**Common URI values.** Use `sip.URI` for SIP/SIPS, telephone and opaque URIs and name-address wrappers. `ParseURI` borrows the exact input range. Cloning and name-address assignment produce independent data. A wrapper exposes its bare child through `Underlying`, and a SIP/SIPS value exposes the dedicated `SIPURI` API through `AsSIPURI`. Utility writing preserves the behavior of each kind. Protocol writing applies the selected field rules.

**One message type.** Parsing, construction and cloning all produce a `*sip.Message`. The same methods read, edit, clone and serialize requests and responses. Ownership depends on how the caller obtained the message. A standalone parsed message can be edited while its input bytes remain shared.

```go
// Message represents one SIP request or response with ordered headers
// and an optional body. Treat all byte slices returned by accessors as
// read-only. Use the editing methods to replace fields. Do not copy a
// Message by value. Call Clone for an independent, editable message.
type Message struct {
	// Unexported fields.
}

// FrameLength returns the byte length of the first frame starting at src[0].
// For a stream, pass the bytes after any leading CRLF pairs. Keep the
// unconsumed suffix for the next call. An incomplete frame needs more
// input. A missing, invalid or excessive length is a framing error.
// For a datagram, FrameLength reports the packet extent. Validate the declared
// body length separately before parsing the message.
func FrameLength(src []byte, mode FramingMode, limits Limits) (int, error)

// DatagramMessageLength selects the SIP extent within one complete datagram.
// It discards surplus octets by returning the selected prefix length and
// reports a framing error if the declared body does not fit in the packet.
func DatagramMessageLength(src []byte, limits Limits) (int, error)

// Parse reads exactly one framed SIP message using the default parser.
// It needs no byte beyond len(src) and leaves src untouched. The message
// borrows src and manages its own parsing metadata. Keep src unchanged
// while using the message or any slices obtained from it. A malformed
// start line returns no message. Recoverable header errors may leave a
// usable message with the remaining rows in order.
func Parse(src []byte) (*Message, error)

// Parse applies p's configuration to one frame and reuses scratch for
// the message and its metadata. The result borrows both src and scratch.
// Finish using the result or clone it before reusing either. Concurrent
// calls need separate scratch and a frozen parser registry.
func (p *Parser) Parse(src []byte, scratch *Scratch) (*Message, error)

// Clone makes an independent, editable copy of m's current start line,
// ordered headers and body, including all edits. Call it while m is valid.
// The copy survives reuse of the original input and scratch. Clone uses
// the application's body duplication hook and fails if it cannot produce
// an independent copy.
func (m *Message) Clone() (*Message, error)

// RequiredCapacity returns a sufficient destination length in bytes for
// WriteToBuffer, including any temporary workspace. No terminator is needed.
// The result applies until the message or a body size bound changes.
// It reports an error on overflow or if a body has no known upper bound.
// It never calls an application body writer.
func (m *Message) RequiredCapacity() (int, error)

// WriteToBuffer encodes the current contents of m directly into dst.
// Parsed messages can be written without cloning. Supply a destination
// that does not overlap any storage referenced by m. Use RequiredCapacity
// when sizing a new buffer. Existing buffers need no sizing pass.
// On success, send only the first n bytes, where n is the returned count.
// No terminator is appended. A final zero in the body counts as data.
// On a capacity or body writer error, discard any partial output.
// Do not modify m while it is being encoded.
func (m *Message) WriteToBuffer(dst []byte) (int, error)
```

The [Go serialization contract](go-requirements.md#write-only-counted-bytes) removes the extra zero byte. The encoder may still need workspace beyond the wire length. For built-in bodies, including multipart, compute `RequiredCapacity` with checked arithmetic. A destination with `len(dst)` at least that large is sufficient. The bound can exceed the minimum. Reuse an existing buffer directly and grow it on a capacity error only when the body can be replayed.

For an [application body writer](../handoff/openspec/specs/sip-message-envelope/spec.md#L505), use a declared upper bound if available. Otherwise report size unavailable, distinguishable from overflow, and permit a single write within the caller's or endpoint's configured limit. Never probe or automatically retry a stateful writer. Validate its returned count against the supplied space and any declared bound. Generate Content-Length from the actual body count. Apply allocation limits before growing storage.

#### Editing shared data

For example, replacing `Max-Forwards: 70` with `Max-Forwards: 69` updates the selected row and invalidates cached output. The original packet still contains `70`. Unchanged rows and the body continue to reference their original bytes. `WriteToBuffer` emits `69` into separate storage. Editing one field does not extend the lifetime of the others.

Keep message metadata private. Replacements capture the new value independently of mutable caller storage. Never overwrite shared input or append into its spare capacity. Concurrent reads require stable data and concurrency-safe application hooks. Serialize edits with all other operations. Never edit during encoding or cloning. Mutators reject edits on read-only messages without changing them. [ADR 0001](adr/0001-shared-buffers.md) describes the storage and reuse rules.

### Endpoint assembly

The `endpoint` package defines the endpoint and its integration handles.
The root `sipforge` entry points forward construction and alias the existing
public types. The endpoint package owns the remaining integration until its
corresponding domain services are fully extracted.

#### Endpoint lifecycle

A live endpoint makes progress without application calls. No `Poll`, `Serve` or manual compatibility mode is planned. Register handlers before enabling ingress. Timer expiry, stream reads, retries and deferred completions continue while the application waits on its own work.

```go
// NewEndpoint creates a live endpoint with its own services, I/O and timers.
// Keep any caller-owned providers in cfg live until Close completes.
// Failure releases acquired resources and leaves no running workers.
func NewEndpoint(cfg Config) (*Endpoint, error)

// RegisterModule loads and starts m, then returns its registration ID.
// A failed hook returns its error and leaves m out of dispatch. Keep m
// valid while registered. Register outside callbacks. Dispatch sees the
// module only after both hooks succeed. Hooks for independent messages
// may run concurrently. Protect any mutable state shared between them.
func (e *Endpoint) RegisterModule(m Module) (ModuleID, error)

// Close stops admission, interrupts I/O, drains accepted completions and
// joins endpoint workers. Call it outside callbacks. Running hooks must
// return for shutdown to finish. If retained service handles prevent
// shutdown, release them and retry. Frame holds can outlive the endpoint.
// Subsequent calls return the same result after shutdown. Caller-owned
// providers remain the caller's responsibility.
func (e *Endpoint) Close() error
```

[ADR 0002](adr/0002-poll-and-lifetime.md) defines concurrency by resource. One reader frames each stream in order. Each message traverses its hooks in order. Events that update the same transaction, dialog or usage are serialized by that owner. Independent owners can run concurrently, including on one endpoint. A hook may submit a response without waiting for its own completion. Never wait inside a hook for work that needs the same owner.

The [change 17 experiment](roadmap.md#dispatch-experiment) checks throughput, isolation, memory bounds and timer lag before fixing worker limits or exporting lifecycle details. Automatic progress is a requirement in every run.

#### Structured logging configuration

Change 78 adds `Config.Logging` with a selected `LoggingBackend`, minimum `LogLevel` and caller-owned `io.Writer`. Its zero value is silent and constructs no sink or worker. The application imports either `logging/zap` or `logging/zerolog` and supplies that adapter's `Backend()` explicitly. A configured backend requires an output; invalid levels and adapter construction failures reject `NewEndpoint` before services start. Backend and level remain fixed for the endpoint lifetime.

```go
import loggingzap "github.com/sipforge/sipforge-go/logging/zap"

cfg.Logging = sipforge.LoggingConfig{
    Backend: loggingzap.Backend(),
    Level:   sipforge.LogInfo,
    Output:  writer,
}
```

The corresponding Zerolog module provides the same configuration contract. Internal code uses the `internal/logging` facade rather than backend APIs. Both adapters write equivalent structured JSON records and serialize concurrent writes. The application retains ownership of output rotation, buffering and flushing; SipForge does not close the writer or fall back to process output. Synchronous logging failures do not change protocol behavior.

Use Debug, Info, Warn and Error according to [ADR 0003](adr/0003-structured-logging.md#severity-and-event-content). Info is limited to low-frequency lifecycle events, while per-message diagnosis belongs at Debug. Protocol responses and ordinary retransmissions are not automatically errors. Emit at the layer that handles an outcome and adds diagnostic context, outside shared locks and after an `Enabled` check for expensive fields.

Every record has a UTC timestamp, severity and stable message, with typed component, endpoint, operation and safe domain fields where applicable. Raw traffic, credentials, authentication material, bodies, URI userinfo and unclassified application error text are prohibited. High-cardinality trace and internal operation identifiers are log fields only, never metric labels.

Adapters extract valid OpenTelemetry span context into neutral `trace_id`, `span_id` and `trace_flags` fields. The core does not import OpenTelemetry. Synchronous events use the context at emission; asynchronous operations capture the neutral value at admission rather than retaining a caller context. SipForge creates no spans, installs no tracing provider or SDK and defines no SIP trace propagation profile.

#### Preparing and sending messages

A `SendContext` groups one prepared `*sip.Message` with its delivery state. Both requests and responses use it. A stateless send needs this state even when there is no transaction. A `Transaction` owns protocol progress, timers and response matching. The `ctx context.Context` argument supplies the operation deadline and cancellation separately.

```go
// SendContext holds a prepared SIP message and the current send attempt's
// routing and encoding state. Use an endpoint to prepare and submit it.
// Do not copy a SendContext by value.
type SendContext struct {
	// Unexported fields.
}

// NewRequest returns a new send context for an unsent request. It copies
// the supplied data. Invalid targets or address fields return nil and an error.
// The caller owns one reference. Release it if the request stays unsent.
func (e *Endpoint) NewRequest(spec RequestSpec) (*SendContext, error)

// NewResponse returns a new send context for an unsent response. Call it
// while in is valid. It copies the request identity, Via and Record-Route
// values so the response can outlive in. The request body and Contact are
// omitted. On success the caller owns one reference. Release it if unsent.
func (e *Endpoint) NewResponse(in *ReceiveContext, code int, reason string) (*SendContext, error)

// Message borrows the prepared message. Edit it before submission or in
// a pre-encoding hook. After acceptance, the endpoint controls all edits.
// Clone the message while it is accessible to keep an independent copy.
func (out *SendContext) Message() *sip.Message

// Destination returns the current attempt's concrete network peer.
// The second result is false before selection or for a local loop.
// A retry may select a different peer.
func (out *SendContext) Destination() (netip.AddrPort, bool)

// Transport borrows the transport selected for this attempt, or returns
// nil before selection. Use it during the hook and do not release it.
func (out *SendContext) Transport() *Transport

// EncodedBytes borrows the read-only wire bytes in a post-encoding hook.
// It returns nil before encoding or after invalidation. It never triggers
// encoding. Copy the bytes before returning if they must outlive the hook.
func (out *SendContext) EncodedBytes() []byte

// Retain returns an independently releasable handle to the same send state.
// Use the returned handle for this reference. Pointer identity may differ.
// Call it before transferring a reference if you need access afterward.
// It shares the message and does not grant concurrent access or edit rights.
func (out *SendContext) Retain() *SendContext

// Release drops one owned reference. Call it once for each reference
// you neither transferred nor released. Never release a hook's borrow.
// The last release frees the context's holds on buffers and transports.
func (out *SendContext) Release()
```

Serialize access to each send context, including separately retained handles. During an accepted send, inspect it only in the designated hooks or completion callback. Retaining a reference keeps the object alive across submission. To preserve the pre-routing contents, clone the message before submitting it. The endpoint invalidates cached bytes on edits and freezes the encoded result for identical retransmissions.

```go
// SendStateless submits out without creating a SIP transaction. On
// rejection the caller keeps its reference and onAttempt will not run.
// Acceptance transfers one reference. Immediate UDP success invokes a
// supplied handler before return. Resolution can delay completion.
// The handler may allow another candidate after a local failure.
// A nil error reports admission. An attempt can still fail before return.
// Canceling ctx stops pending local work.
func (e *Endpoint) SendStateless(ctx context.Context, out *SendContext, onAttempt SendHandler) error

// StartClientTransaction submits a prepared request. Rejection leaves
// the caller's reference intact and returns nil and an error. Admission
// transfers one reference and returns an owned transaction and nil error.
// Release it when finished. The handler receives responses and local
// outcomes. Canceling ctx does not send SIP CANCEL.
func (e *Endpoint) StartClientTransaction(ctx context.Context, out *SendContext, onEvent TransactionHandler) (*Transaction, error)

// Release drops the caller's owned transaction reference. Protocol timers
// and transaction cleanup follow the state machine independently.
func (t *Transaction) Release()
```

#### Keeping a received message

The receive callback already scopes the borrow to one call. Returning ends it automatically. A reader needs no `Release` call. A separate `WithFrame` helper would duplicate this scope. `ReceiveContext` and `FrameRef` expose the same `*sip.Message` through a narrow `sipforge.MessageView` interface. Copy a single Call-ID or tag if that is all you need. Use `in.Message().Clone()` for an editable message, `in.HoldFrame()` for deferred read-only processing or `in.Clone()` to redispatch with peer and transport information.

```go
// MessageView exposes a received message for the lifetime of its borrow.
// Copying the interface does not extend that lifetime. Clone before editing.
type MessageView interface {
	// IsRequest reports whether the start line describes a request.
	IsRequest() bool

	// StatusCode returns the response status or zero for a request.
	StatusCode() int

	// Clone copies the message into independent, editable storage.
	// It fails if the application body cannot be duplicated.
	Clone() (*sip.Message, error)
}

// ReceiveContext associates a received SIP message with its peer and
// transport. A receive hook borrows it for the duration of the call.
// Do not copy a ReceiveContext by value.
type ReceiveContext struct {
	// Unexported fields.
}

// Message borrows the read-only SIP message while in is valid.
func (in *ReceiveContext) Message() MessageView

// Peer returns the observed network source, independent of the Via field.
// The second result is false for a local loop without a network peer.
func (in *ReceiveContext) Peer() (netip.AddrPort, bool)

// Transport borrows the receiving transport while in is valid.
// The caller must not release this borrowed transport.
func (in *ReceiveContext) Transport() *Transport

// HoldFrame keeps the received SIP bytes and parsed message readable
// after the callback returns without copying them. The borrowed receive
// context still expires on return. The hold keeps no transport alive.
// If the retention limit is reached, HoldFrame returns an error and the
// original message remains readable for the rest of the callback.
func (in *ReceiveContext) HoldFrame() (*FrameRef, error)

// Clone copies the message and peer metadata for later dispatch on the
// live endpoint. The clone retains the same transport and starts without
// module-private state. On failure the original context is unchanged.
func (in *ReceiveContext) Clone() (*ReceiveContext, error)

// Release frees an owned clone and its transport reference. Call it once
// before endpoint shutdown. Never release a borrowed callback argument.
func (in *ReceiveContext) Release()

// Message borrows the held read-only message until the frame is released.
// A worker may read it after a synchronized handoff.
func (f *FrameRef) Message() MessageView

// Release drops one frame hold. Call it exactly once after all readers
// finish. The message and its borrowed slices then expire for this holder.
func (f *FrameRef) Release()
```

The interface above shows representative reads. Review the required header, URI and body accessors with receive consumers in 24–26. Keep mutators, mutable child objects and wire operations out of the interface. `*sip.Message` implements it directly without a second representation or a wrapper allocation. Calling an edit method on the interface fails to compile. A type assertion can recover the pointer, so the underlying message still rejects edits while read-only. Borrowed slices remain read-only by contract.

#### Ownership summary

Create an endpoint directly from configuration. Each endpoint owns its services and limits. Close releases them without affecting other endpoints. There is no thread participation API, shared startup counter, mutable status registry or caller-managed allocation scope. Keep optional providers alive until their last dependent endpoint closes.

| Object | Validity and release |
| --- | --- |
| Standalone `*sip.Message` | Parsed messages borrow input and any supplied scratch. Constructed messages and deep clones own their data. No frame release is needed for standalone messages. |
| Borrowed `ReceiveContext` | Valid during dispatch. A frame hold keeps the read-only message available until `Release`. A receive clone owns its copied message, peer information and transport hold until `Release`. |
| `SendContext` | Preparation grants one owned reference. Retain before transfer if needed later. Admission ends caller edits. Release each untransferred reference. |
| Transaction or dialog | Borrow only within a protected callback or guard. A live lookup returns an owned handle acquired under registry protection. A snapshot owns its immutable data. Protocol termination and memory reclamation are separate. |
| Registration, session, subscription or publisher | Application-created usage with explicit end and release operations. Protocol methods prepare or submit requests. Releasing a local handle alone emits no implicit network request. Keep terminal notification context live through delivery. |
| Operation context | Caller supplies cancellation and deadlines for the named operation. Stop watching it at completion. Pending DNS, dial and send work observes cancellation. Protocol retention timers belong to their state machine. |

Use the opt-in [reference diagnostics](adr/0001-shared-buffers.md#reference-diagnostics) to locate outstanding acquisitions during development. Each owned handle may be released or transferred once. With tracking enabled, a second release or a release after transfer panics before a second decrement. With tracking disabled, these programming errors have undefined behavior.

#### Admission and lookup

**Acceptance transfers one prepared reference. Rejection leaves it with the caller.** Apply this to requests and responses through endpoints, transactions, dialogs, registration, subscription and publication. A submission error means rejection, with no completion. Busy refusal leaves the handle usable. A nil submission error means acceptance, including queue admission. Preserve a distinct queued outcome where specified. Commit transfer before any inline handler. Subsequent failures belong to the accepted operation, even when reported before return. The library releases the transferred reference on every terminal path. Separately retained handles are independent.

For example, if a publication client refuses a busy submission, the application may retry or release the handle. If the client accepts it into the queue, the application must not release that handle, even if sending later fails. This rule also applies to a dialog send rejected before admission.

Keep raw byte sends separate. They have no prepared reference to transfer. Preserve eligibility of reserved deregistration after client destruction. Attempting to use a single-use authentication token consumes that token independently of the prepared request's admission.

Acquire a reference atomically with lookup before releasing the registry lock. Retirement prevents new lookups. Existing references keep state readable through release. Use independent snapshots for read-only inspection after retirement. A snapshot cannot authorize a live operation or replace a required dialog guard. Borrowed composite response handles stay inside the protected callback. Never expose a bare borrowed pointer after return. Transaction lifetime is managed internally. Keep explicit frame, transport and usage holds where release controls reclamation. For INVITE sessions, release reports whether it finalized the session.

## Message path

1. **Find a frame.** A datagram is one packet. Apply its declared length separately, discarding surplus, rejecting a shortage and using the remainder if absent. For TCP and TLS, skip complete leading CRLF pairs, require exactly one valid Content-Length including compact `l`, deliver complete frames in order and retain only pending input. Distinguish incomplete, missing, invalid, oversized and truncated-at-EOF outcomes. Reject ambiguous framing before header recovery.
2. **Parse into `sip.Message`.** Borrow ranges of the frame. Keep request and response start lines distinct, method tokens case-sensitive, headers in input order with original generic spelling and repeated rows. Support compact aliases, typed list expansion, folding where legal, URI context rules and unknown fields. Return ordered diagnostics for recoverable rows. A bad start line fails the whole envelope. Mandatory transaction and role checks run after structural parsing.
3. **Dispatch or retain.** Borrow immutable spans for synchronous processing. Use [ADR 0001](adr/0001-shared-buffers.md) for shared segments, scratch, pinning and admission. Long-lived state captures only the needed values. XML retains lexical reference spellings. Received multipart raw spans share storage, nested entities preserve counted payloads and DNS decoding owns independent results.
4. **Prepare and route.** Copy caller-owned constructor inputs as required. Preserve identity, tag and header ordering. Distinguish inspection from reversible strict or loose route preparation. Apply transport and security requirements, resolve candidates, fill Via, then run transmit hooks with a selected destination. A veto stops emission. Invalidate cached output after structured mutation.
5. **Encode and send.** Emit CRLF, validate singleton and parameter rules at the wire boundary, and use actual entity octets, including embedded zeros. Respect accurate explicit metadata. Bound application writers and propagate errors. Write the counted envelope without appending a terminator. Failed output is unusable. Expose, freeze and send only `dst[:n:n]`. Every replay uses that same extent, excluding any unused workspace.

### Extension points

Endpoint-local modules load then start. Receive hooks run in priority and registration order until handled. Transmit hooks run in reverse order with explicit pre-encoding mutation and post-encoding inspection. A bare endpoint is silent. Capability lists are independent of module lifetime. Support manual resume from a validated dispatch position. Configure custom header names and compact aliases before sharing the parser. New endpoints have no inherited custom registrations. Allow the specified resolver replacement, body writer and duplicator, authentication, offer, event-package and policy callbacks. Avoid a process-global registry.

## Execution, transport and routing

### Callback timing

[ADR 0002](adr/0002-poll-and-lifetime.md) defines callback order, automatic progress, cancellation, timer ownership and shutdown. Use closures for application data and typed identities where callers compare, cancel or complete operations. Avoid retaining a message just to correlate callbacks. Document callback timing per operation. Supplied callbacks run before return for [immediate stateless structured UDP success](../handoff/openspec/specs/sip-endpoint/spec.md#L361) and [immediate raw IPv4 UDP sends to literal SIP URIs](../handoff/openspec/specs/sip-endpoint/spec.md#L461). Immediate explicit raw success has no callback. Other paths follow their own requirements without a general promise of inline delivery or goroutine affinity. Pending operations retain identity through terminal notification. Distinguish local send success from peer reception. Preserve callback-controlled candidate continuation and prevent duplicate terminal delivery.

### Transport ownership

Use Go listeners, connections and datagrams behind the transport boundary. Pass `netip.AddrPort` by value without socket address sizes or caller-managed output slots. Keep native options, registration identities and operation storage internal. Exclude standalone unbound handles, would-block probes, synthetic completion posting and backend-specific timing from the portable API. Reject truncated datagrams before SIP dispatch. Keep any disabled-IPv6 parser policy independent of platform lookup capability.

Independent prepared UDP sends reserve existing socket operation and byte
budgets before waiting for the registration write slot. The oldest prepared
waiter receives the slot after the previous write clears its deadline. Caller
ownership transfers only after the endpoint commit validates the live binding
and cancellation. Quiesce and retirement wake waiting work and join its
reservations. The ordinary socket operation and active socket lane policies
retain their immediate occupied-direction refusal.

The endpoint owns TLS deadlines and cancellation. Accept only settings supported by the selected backend. Reject unsupported policy requests explicitly. Distinguish configured versions, negotiated values, verification details and application veto.

The outgoing Go TLS profile requires a trusted certificate chain and a matching DNS or IP subject alternative name before releasing a stream. Trust roots, reference identity, SNI, local credentials, server client-certificate requirements and an additional verification callback are configurable. The callback can veto before local establishment. A trust or identity failure produces terminal diagnostics. This profile replaces the disabled enforcement defaults and reporting-only establishment in secure sockets 2, 12 and 15 and the corresponding SIP transport 46 case. [RFC 9525 §6.6](https://www.rfc-editor.org/rfc/rfc9525.html#section-6.6) describes automated client handling of identity failures.

TLS plaintext operations share the active socket budget and callback claims. Deliver any final bytes before a continuing read's terminal result. Orderly shutdown sends `close_notify` under a bounded deadline. Forced retirement cancels pending I/O and suppresses unclaimed reads. A transport EOF and receipt of a TLS closure alert are distinct observations. Reply to observed TLS 1.2 closure alerts when the write direction can safely send the alert. [RFC 5246 §7.2.1](https://www.rfc-editor.org/rfc/rfc5246.html#section-7.2.1), [RFC 9846 §6.1](https://www.rfc-editor.org/rfc/rfc9846.html#section-6.1).

Digest algorithm availability follows implementation support and policy independently of TLS enablement.

Keep network addresses typed with family, port and zone. Separate endpoint parsing from numeric conversion and platform lookup. Restrict socket behavior to its defined profiles. An attached UDP socket transfers ownership on success. Separate bind, published identity, Via, Contact and observed peer. Serialize pause and restart outside transport callbacks. Keep the local loop transport's delay, discard and failure controls deterministic. Reuse eligible TCP connections by peer and type and TLS connections additionally by server name and compatible security policy. Explicit selectors, connection failure, EOF, inactivity and graceful or forced withdrawal affect acquisition separately from held lifetime.

Route responses using the existing reliable flow or Via, received, maddr and rport as applicable. A helper preference cannot authorize a SIPS downgrade.

### SIP WebSocket transport

[RFC 7118](https://www.rfc-editor.org/rfc/rfc7118.html) adds a reliable
WebSocket transport to the endpoint for clients and dedicated listeners.
It uses one WebSocket message per SIP message and permits an omitted
Content-Length on receipt. TCP and TLS keep byte-stream framing.
WebSocket responses use the original receiving connection. The endpoint
keeps observed socket addresses independent of the WebSocket authority
used for HTTP and TLS verification. The existing Go handoff requirements
remain applicable to their respective transport profiles. See the
[approved design and handoff mapping](../openspec/changes/archive/2027-01-02-add-sip-websocket-transport/design.md).

### Name resolution

Follow [SIP routing requirements 15–28](coverage.md#sip-routing) in this order.

1. An installed application location provider receives **all** destinations, including literals. Preserve its status, token, endpoint metadata and synchronous or deferred completion. Removing it while idle restores built-in selection.
2. Built-in location handles literals with `netip` and no DNS. Without configured DNS, use [net.DefaultResolver.LookupNetIP](https://pkg.go.dev/net#Resolver.LookupNetIP) with the caller's context and requested family. Apply the explicit or transport-default port. Skip SRV and NAPTR. Complete literals and successful platform lookups inline. Platform lookup can block the submitting caller, so honor its deadline and hold no shared locks. Allocate no SipForge DNS socket, cache, timer or worker for this path.
3. With explicitly configured DNS, use address queries directly for an explicit port. Otherwise select the transport-specific SRV service, without NAPTR. Preserve priority, weight and family. Distinguish a [sole root target](https://www.rfc-editor.org/rfc/rfc2782.html#page-5), missing service data and unresolved advertised targets. Keep the helper and SIP fallback rules separate. Successful fully cached locations complete inline. Run cold exchanges asynchronously and deliver one completion.

**Compatibility profile.** For a hostname with neither transport nor port specified, [RFC 3263 §4.1](https://www.rfc-editor.org/rfc/rfc3263.html#section-4.1) recommends NAPTR (SHOULD). [Routing requirement 19](../handoff/openspec/specs/sip-routing/spec.md#L245) explicitly omits this step. Configured lookup starts with a single SRV owner, `_sip._udp`, `_sip._tcp` or `_sips._tcp`. This can miss a preferred transport or a service reachable only via another SRV owner advertised by NAPTR. Deployments needing that selection can install an application location provider. Preserve SIPS restrictions on every path.

[LookupSRV](https://pkg.go.dev/net#Resolver.LookupSRV) is suitable for providers that need ordered SRV targets alone. The result omits TTLs and Additional records. [DNSError.IsNotFound](https://pkg.go.dev/net#DNSError) covers both an absent name and missing records of the requested type. Those distinctions affect [DNS resolution](coverage.md#dns-resolution) requirements 6, 12, 21 and 23–24. A custom dialer alone cannot supply the decoded response, retry and completion contract.

Keep configured DNS separate from the default path. At integration, let the endpoint consume a narrow lookup contract implemented by the configured service, keeping packet types out of the core API. The `dns` package uses a standard-library codec to preserve the complete flags word and enforce counted, class-sensitive record and compression rules. The evaluation of `golang.org/x/net/dns/dnsmessage` found these checks still required a separate walk of the wire packet. [Codec evaluation](stdlib.md#dns-messages)

Supply a live configured resolver as `Config.DNSResolver`. Ownership remains with the application, which keeps the resolver available until its endpoints close. A configured location uses the endpoint's existing admission and correlation slot. Endpoint shutdown cancels its own DNS subscriptions. SIP fallback events are recorded during selection and emitted at completion so synchronous output cannot delay the arrival of an address question.

The resolver owns pending query memory and uses durations for delays. Omit reserved arguments. Use closures for application data and typed identities for cancellation or correlation. Keep one subscription per caller even when queries share an exchange. Preserve explicit synchronous cancellation notification when requested. A cancelled subscriber cannot consume another subscriber's result.

Limit additional logic to uncovered behavior such as full reply correlation, retry budgets and probing, per-resolver TTL and negative caching, manual insertion, reset generations and shared pending queries with independent cancellation. Preserve final-dot key distinctions. Implement only the specified client profile. No recursive DNS server or general-purpose DNS infrastructure is needed.

The configured resolver owns the sockets used for cold exchanges. Connected UDP and a random query identifier bind each accepted reply to its peer, local source and full question. Each exchange snapshots its retry policy and can send up to three times per peer. Admission bounds active exchanges and subscriptions, including callbacks in progress. Cache bounds cover both entry count and retained bytes. The resolver can be configured separately with the shared logging backend contract and owns its diagnostic sink until close. [Configured resolver design](roadmap.md#configured-dns)

## Protocol state and time

For each machine, specify input, state guard, output, timer changes, retained data and terminal action in its change. Match ordinary client responses by branch and CSeq method and magic-cookie server requests by branch, sent-by and method, with explicit ACK and CANCEL rules. Separate merged requests from duplicates. Start with the handoff timer defaults of T1 500 ms, T2 4 s, T4 5 s and TD 32 s. Keep independently configured TD separate from nominal 64 × T1 rules. Omit the ineffective convenience timeout argument. Caller cancellation and protocol deadlines remain distinct.

| Owner | Progress and completion |
| --- | --- |
| Non-INVITE | Client Calling → Proceeding → Completed → Terminated with E/F/K. Server Trying → Proceeding → Completed → Terminated with J. Apply reliable-transport exceptions, suppress duplicate finals and replay the latest response. Enforce [RFC 4320](https://www.rfc-editor.org/rfc/rfc4320.html#section-4) for 100 timing and local timeout versus wire 408. Eligible failover creates a fresh transaction. |
| INVITE | Calling uses A/B, Proceeding stops periodic sends and may have a separate deadline. Failure uses transaction ACK and D on the client, G/H and Confirmed/I on the server. Success enters Accepted through M or L for 64 × T1, including reliable transports. Deliver repeated and forked successes without resetting deadlines under [RFC 6026](https://www.rfc-editor.org/rfc/rfc6026.html#section-7). CANCEL has its own non-INVITE result. |
| Dialog | Index Call-ID and local and remote tags. Maintain early and confirmed branches, route set, remote target, independent sequence spaces and capabilities. A dialog builds successful ACKs. Confirmed routes remain stable across target refresh. Retire after usages, pending transactions and holds drain. |
| INVITE session | Coordinate early progress, Connecting, Confirmed and Disconnected. Own repeated success responses and ACK replay, BYE gating, forks, cancellation races and redirects. Separate preview, pending offer and committed descriptions. Serialize overlapping offers. PRACK, UPDATE and session refresh own distinct transactions and deadlines. |
| Registration and publication | Prepare separately from submission. Track binding grants or publication tags, busy or queued state, authentication continuations, retries, renewal and destruction. Keep per-operation outcomes separate from automatic refresh. |
| Subscriptions | Track dialog, package and Event ID per usage. Admit initial branches only within the original Timer N window, including NOTIFY before a response. Maintain independent grant, renewal and termination state. Apply package-specific branch limits and commit candidate content only on acceptance. |

Authentication hooks prepare credentials and verify proofs separately from authorization. Challenges preserve origin versus proxy roles. A fresh authenticated transaction increments CSeq and changes branch while preserving Call-ID. Respect algorithm and qop profiles, stale handling and single-use deferred tokens. Never challenge ACK or CANCEL.

Use Pion SDP for full session documents in either role. Verify actual emitted entities against Pion and consume Pion output, including multipart, offerless, modified, ICE and recording exchanges. Treat Trickle ICE INFO as a separate fragment grammar with per-branch eligibility, generation and ordering rules. Keep REFER acceptance independent of action success. Use a separate recording dialog and the corrected recording media type. Keep message-summary construction and recording metadata policy with the application. Typed presence, dialog events and composing documents build on the lexical XML contract.

## Errors, limits and observability

Return typed errors for syntax and coordinates, frame boundaries, capacity, lifecycle, resolution, transport, TLS verification and local timeout. Include operation and safe status information, wrap applicable causes for `errors.Is` and `errors.As`, and preserve context cancellation. A received SIP response, including a 4xx or 5xx, is a protocol result. A local timeout can carry a 408 cause without a received message. Use nonnegative byte counts and separate errors for I/O and send completions. Process received stream bytes before reporting a simultaneous EOF. Partial transmission followed by an error fails a whole send. Keep wrapped causes usable after endpoint shutdown without registering numeric status ranges. Preserve verification details separately.

Review finite defaults and overflow behavior in the first consuming change for input bytes, header rows and lengths, parser scratch, MIME and XML depth, DNS records and compression traversal, cache, pinned buffers, pending bytes, registrations, connections, timers, transactions, forks, retries and workers. Limit counts and bytes independently. Reject before partial admission. Budget handshake, establishment, incomplete-frame and shutdown waits explicitly. Validate defaults against legitimate large SDP and recording examples.

Expose optional local counters and event observers for queue depth, reserved bytes, refusals, retransmissions, timer lag, transport state and completion causes. Call observers outside locks under the same lifetime rules as other hooks. Keep metric labels bounded and independent of trace or operation identifiers.

Structured logging follows [ADR 0003](adr/0003-structured-logging.md). It is endpoint-local, disabled by default and configured through an explicitly imported Zap or Zerolog adapter module. Default root clients acquire no Zap, Zerolog or OpenTelemetry dependency. Logging must remain observational: it cannot alter admission, state transitions, errors or callback outcomes, and it adds no unbounded queue or goroutine. Use the approved severity policy, stable messages, typed fields and trace correlation. Avoid unsolicited output, raw traffic, credentials, message bodies, sensitive identifiers and unclassified application errors.

Initial instrumentation covers endpoint lifecycle, transport and codec admission, routing, stateless and transaction processing, dialogs and terminal completion. Each later protocol change must evaluate its new lifecycle, failure, overload and state-transition boundaries, add proportionate events and test privacy and trace propagation where context exists. A requirement gains no implementation credit merely because a logging statement exists; the event contract needs test evidence.

## Verification

* Use independently authored fixtures, explicit expected wire bytes, round trips, negative tables and bounded fuzzing of parsers, framing and serialization. Assert copy independence and borrowed sharing. Test under buffer reuse and allocation pressure.
* Use controlled clocks, event barriers, the loop transport and local UDP, TCP, TLS and DNS peers. Record ordered transitions, transmissions, timer counts, retained references and callback counts. Run contention, cancellation and repeated-close tests with the race detector. Avoid sleeps for synchronization.
* For Go changes run `gofmt -l` on changed Go files, `go test -timeout 2m ./...`, `go test -race -timeout 5m ./...` where supported, `go vet ./...`, `go build ./...` and available project checks. Run these module checks separately for the root and every affected nested logging adapter. Run strict OpenSpec validation and independent review per [roadmap](roadmap.md). Report unsupported or unrun checks. The timeouts are proposed starting values.
* For logging changes, compile a temporary external zero-configuration client with `GOWORK=off` and inspect its module list, package dependencies and binary metadata. Zap, Zerolog and OpenTelemetry must be absent until the client imports an adapter. Test each adapter independently and compare equivalent JSON records and trace fields.
* Measure the [allocation and throughput targets](adr/0001-shared-buffers.md#acceptance) with repeated `go test -run '^$' -bench . -benchmem -count 5` runs on affected packages plus controlled load and heap profiles. Compare like workloads. Do not infer low retained memory from allocations/op.
* Keep standard verification local and reproducible. Cross-implementation network testing requires a separately approved controlled environment. No live external services, accounts or real credentials in default tests.

## Decisions for review

The [Go adaptations](go-requirements.md) are part of the approved design. Resolve specific implementation choices and compatibility profiles in their owning changes.

| Decision | Review scope |
| --- | --- |
| Module and API | Review the module path and exact exported signatures. Check the receive-only interface, capacity contract and parser allocation targets at 10–13. |
| Endpoint execution | Verify automatic progress, callback isolation and resource budgets in [17](roadmap.md#dispatch-experiment). Review concrete limits and shutdown behavior before export. |
| SIP discovery | Confirm the [restricted DNS profile](#name-resolution) for 31 and 77. Follow routing requirement 19 and omit NAPTR despite the [RFC 3263 §4.1](https://www.rfc-editor.org/rfc/rfc3263.html#section-4.1) recommendation. Document the reachability tradeoff and provider override. |
| Backend profiles | Test socket ownership, truncation detection, cancellation and TLS diagnostics on the proposed platforms in 15–22. Review any missing platform support before adding adapters. |
| Compatibility | Keep URI utility behavior distinct from protocol output, configured transaction deadlines distinct from standards timing, and named Bearer, legacy Digest, optional AKA, XPIDF and receive-only legacy recording types explicit. Review the enabled algorithm policy under the [authentication requirements](coverage.md#sip-authentication). Defer any optional backend pending provenance and license review. |
| Dependencies | Change 48 uses the handoff's Pion SDP v3.0.20 for full SDP and selects Randutil v0.1.0 transitively. Both modules use MIT licenses and their Go directives fit the Go 1.25.0 baseline. See the [dependency evidence](progress.md#48-add-session-descriptions) for the module and package graphs and upstream test-only selections. Treat Pion ICE v4.2.7, STUN v3.1.5 and TURN v5.0.9 as external interoperability references for supplied data. Review test imports separately. Change 78 reviews versions, Go 1.25 compatibility, transitive graphs and licenses for MIT-licensed Zap and Zerolog plus Apache-2.0 OpenTelemetry Trace API in the separate adapter modules. Those modules must not enter the default root graph. |
