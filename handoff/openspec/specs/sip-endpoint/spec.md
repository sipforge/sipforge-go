# sip-endpoint Specification

## Purpose

Define the externally driven SIP endpoint lifecycle, module hooks, and construction and transport submission of individual SIP messages. Request and response destination calculations follow the SIP routing capability. Transaction and dialog state belong to their respective capabilities.

## Requirements

### Requirement: Endpoint creation and identity

With an initialized runtime and a live resource provider, endpoint creation SHALL report status and return a live endpoint on success. Its name SHALL retain the supplied value independently of the caller's name storage. If omitted, the name SHALL use the local hostname. The caller SHALL keep the provider valid while the endpoint uses it.

#### Scenario: Explicit name survives input reuse

- **WHEN** the caller successfully creates an endpoint named `edge-probe` and overwrites the input name storage
- **THEN** the endpoint SHALL still expose `edge-probe`

#### Scenario: No explicit name

- **WHEN** the caller creates an endpoint without supplying a name
- **THEN** the endpoint name SHALL equal the local hostname

### Requirement: Endpoint service access

A live endpoint SHALL expose its associated timer service, I/O queue and transport manager. It SHALL provide allocation scopes that callers can release after their dependent work completes.

#### Scenario: Work using a live endpoint

- **WHEN** the caller obtains the associated services and an allocation scope from a live endpoint
- **THEN** the service handles SHALL identify the endpoint's live services
- **AND** the caller SHALL be able to allocate in the scope and release it after the allocations are no longer in use

### Requirement: Finite endpoint polling

Endpoint polling SHALL service timers and I/O using a caller-supplied finite maximum wait. A zero limit SHALL allow a nonblocking check for events. The operation SHALL report success or failure separately from the optional count of events handled by the poll.

#### Scenario: Idle nonblocking poll

- **GIVEN** a live endpoint with no pending events
- **WHEN** the caller polls with a zero wait and requests an event count
- **THEN** the call SHALL succeed with a count of zero

#### Scenario: Due timer and one ready I/O operation

- **GIVEN** a single poller with one due timer and one registered UDP receive ready before the poll, and no other work
- **WHEN** the caller performs a finite positive poll with a count
- **THEN** both callbacks SHALL run and the successful poll SHALL report two events

#### Scenario: Count omitted

- **WHEN** the caller polls an idle endpoint with a finite limit and omits the count
- **THEN** the operation SHALL still report successful polling

### Requirement: Poll wait and timer deadline

The endpoint SHALL limit the I/O wait to the earlier of the finite caller limit and the next pending endpoint timer deadline. A timer that becomes due during the wait MAY be dispatched on a subsequent poll. The wait limit applies to waiting for events.

#### Scenario: Timer before the caller's wait limit

- **GIVEN** a single poller, no ready I/O, and an endpoint timer due sooner than the supplied positive maximum wait
- **WHEN** the caller polls and continues polling through the expiry
- **THEN** the earlier deadline SHALL bound the event wait
- **AND** exactly one expiry callback SHALL run during polling

### Requirement: Endpoint one-shot timer processing

The endpoint SHALL schedule one-shot timers by relative delay and dispatch eligible expiries during polling. Cancellation of a pending timer before dispatch SHALL suppress its callback and allow reuse of the entry. In the single-poller profile the callback SHALL run on the polling thread.

#### Scenario: Dispatch requires polling

- **GIVEN** a scheduled endpoint timer and one polling thread
- **WHEN** the delay elapses before that thread polls
- **THEN** no callback SHALL run before the poll
- **AND** the poll that dispatches the expiry SHALL invoke the callback once on that thread

#### Scenario: Rearm after cancellation

- **WHEN** the caller cancels an endpoint timer before dispatch and subsequently rearms the entry
- **THEN** the cancelled schedule SHALL produce no expiry
- **AND** the rearmed schedule SHALL be eligible for delivery at its own deadline

### Requirement: Shared resource ownership for endpoint timers

A successful grouped timer schedule SHALL publish the caller's timer identifier and retain the supplied shared resource while pending. The endpoint timer service SHALL release its reference after expiry delivery or pending cancellation.

#### Scenario: Expiry and cancellation balance references

- **GIVEN** two timer entries and an independently retained shared resource
- **WHEN** the caller successfully schedules both with explicit identifiers, cancels the first while pending and polls to dispatch the second
- **THEN** each successful schedule SHALL make its own identifier observable
- **AND** the timer service SHALL release each acquired reference on its respective completion path

### Requirement: Endpoint exit callbacks

With polling quiescent and pending transactions already terminated, destroying an endpoint SHALL invoke its registered exit callbacks synchronously in registration order, once per registration. Callbacks SHALL receive the endpoint identity and SHALL treat endpoint-owned services as unavailable. Exit registrations SHALL be scoped to the endpoint.

#### Scenario: Ordered callbacks and duplicate registration

- **GIVEN** one endpoint with exit registrations A, B and A in that order
- **WHEN** the caller destroys it quiescently and later creates another endpoint
- **THEN** the first destruction SHALL invoke A, B and A before it returns
- **AND** the new endpoint SHALL start without those exit registrations

### Requirement: Module registration and identity

With registration capacity available, the endpoint SHALL accept a live descriptor with a distinct name, priority and unassigned identity when its lifecycle hooks succeed. Registration SHALL invoke an optional load hook with the endpoint, then an optional start hook. Successful registration SHALL expose a nonnegative identity unique among the endpoint's currently registered modules. The caller SHALL keep the descriptor valid during registration and while registered.

#### Scenario: Optional lifecycle callbacks

- **WHEN** the caller successfully registers a module with load and start hooks and a second distinct module with neither
- **THEN** the first module SHALL receive load before start
- **AND** the two registrations SHALL expose distinct nonnegative identities

### Requirement: Module registration failures

If load fails, registration SHALL return its status and skip start. If start fails, registration SHALL return its status without invoking stop or unload within that call. In either case the module SHALL remain unavailable for dispatch.

#### Scenario: Load refuses registration

- **WHEN** a module's load hook returns an application error
- **THEN** registration SHALL return that error and SHALL skip start
- **AND** subsequent dispatch SHALL omit that module

#### Scenario: Start refuses registration

- **WHEN** load succeeds and the module's start hook returns an application error
- **THEN** registration SHALL return that error without calling stop or unload
- **AND** subsequent dispatch SHALL omit that module

### Requirement: Explicit module removal

Removing a registered module SHALL call its optional stop hook and then its optional unload hook. Successful removal SHALL invalidate its registration identity and exclude the module from subsequent dispatch.

#### Scenario: Remove a registered module

- **WHEN** the endpoint successfully removes a registered module with both hooks
- **THEN** the module SHALL receive stop followed by unload
- **AND** its identity SHALL become unassigned and dispatch SHALL omit it

### Requirement: Module removal failures

An explicit removal whose stop fails SHALL return that failure and skip unload. An unload failure after a successful stop SHALL be returned. After either tested failure mode, the same descriptor SHALL be eligible for another removal attempt once the failing hook is corrected.

#### Scenario: Retry after a failing hook

- **WHEN** a module removal reports a configured failure from stop or unload, and the caller clears the failure before retrying
- **THEN** the first call SHALL expose the failing hook's status
- **AND** the retry SHALL be able to remove the module

### Requirement: Module lifecycle on quiescent endpoint destruction

When all remaining module hooks succeed during quiescent destruction, the endpoint SHALL execute the registered stop hooks in reverse receive-dispatch order, followed by the registered unload hooks in the same order. Modules previously removed SHALL be excluded.

#### Scenario: Destroy an endpoint with multiple modules

- **GIVEN** two remaining modules A and B in receive order, both with stop and unload hooks
- **WHEN** the endpoint is destroyed quiescently
- **THEN** the hook sequence SHALL be stop B, stop A, unload B, unload A

### Requirement: Inbound module dispatch

For valid incoming requests and responses, the endpoint SHALL call the corresponding receive hooks in ascending numeric priority, breaking ties by registration order. A module without a hook for the message kind SHALL be skipped. Returning handled SHALL stop dispatch.

#### Scenario: An equal-priority module consumes the message

- **GIVEN** receive hooks on A, B and C in increasing dispatch order, with A and B at equal priority and A registered first
- **WHEN** A returns unhandled and B returns handled for a valid incoming SIP request
- **THEN** the request hooks SHALL run on A and B in order and C SHALL receive no callback

#### Scenario: Route a response to response hooks

- **WHEN** the endpoint dispatches a valid incoming response whose first registered module offers only a request hook
- **THEN** it SHALL skip that module and continue with the applicable response hooks in receive order

### Requirement: Manual receive dispatch position

Manual dispatch of a valid receive context SHALL traverse the normal receive sequence by default. When supplied, a start module SHALL be the inclusive origin. A nonnegative offset SHALL skip that many module positions from the origin before applying an inclusive minimum priority. An unregistered origin or an offset beyond the traversal end SHALL return not found without invoking modules. A successful traversal SHALL optionally report whether a module handled the message.

#### Scenario: Offset and minimum priority

- **GIVEN** receive order A, B, C with respective priorities 10, 20 and 30 and no other module positions between them
- **WHEN** the caller manually dispatches from B with offset 1 and minimum priority 30, and C declines the message
- **THEN** only C SHALL receive a callback
- **AND** the result SHALL be success with handled false if requested

#### Scenario: Invalid origin

- **WHEN** the caller manually dispatches from an unregistered module
- **THEN** the result SHALL be not found and no module SHALL receive a callback

### Requirement: Receive context retention

Receive hooks SHALL expose a borrowed context during the call. A caller-owned clone SHALL contain independent parsed message data and copied peer metadata, refer to the same retained transport, and start without inherited module-private context. The caller SHALL be able to dispatch the clone while the endpoint is live and SHALL release the clone when finished.

#### Scenario: Defer receive processing

- **WHEN** a hook clones its receive context and the caller manually dispatches the clone after the original hook returns
- **THEN** the later hook SHALL receive the copied message and peer information with the same retained transport
- **AND** the original module-private context SHALL be absent from the clone before later dispatch

### Requirement: Unhandled ingress without protocol handlers

With a bare endpoint, ordinary IPv4 UDP ingress that no module handles SHALL complete local dispatch without generating a response or forwarding the message. Registering capability tokens alone SHALL leave this behavior in effect.

#### Scenario: Advertised method with no handler

- **GIVEN** a live endpoint without transaction, proxy or user-agent modules and with an observer that always returns unhandled
- **WHEN** the endpoint receives a valid OPTIONS request for which Allow contains OPTIONS
- **THEN** the observer SHALL see the request and continued polling SHALL produce no SIP reply or forwarded datagram

#### Scenario: Unhandled incoming response

- **GIVEN** the same endpoint profile
- **WHEN** the endpoint receives a valid ordinary 200 response with a suitable top Via sent-by
- **THEN** the observer SHALL see the response and continued polling SHALL produce no forwarded datagram

### Requirement: Outbound module dispatch

For a fresh structured SIP request or response submitted to an ordinary UDP transport, the endpoint SHALL invoke the respective transmit hooks in descending numeric priority with ties in reverse registration order. During the hook, the selected transport and destination socket address SHALL be visible.

#### Scenario: Transmit response with equal priorities

- **GIVEN** response hooks on A and B at the same priority, registered in that order
- **WHEN** a fresh response is submitted to the selected UDP destination
- **THEN** B SHALL run before A and both SHALL see the selected transport and peer tuple

### Requirement: Outbound module veto

A transmit hook's non-success status SHALL stop further transmit hooks and prevent emission of that message. The low-level send SHALL return that status for an immediate veto.

#### Scenario: Reject a transmit attempt before emission

- **WHEN** a transmit hook rejects a structured UDP request with a chosen error
- **THEN** the low-level call SHALL return that error, later hooks SHALL be skipped, and the peer SHALL receive no datagram for that request

### Requirement: Structured transmit hook mutation

A transmit hook before encoding SHALL be able to modify a fresh structured message in its transmit scope. Later application hooks SHALL see the change and encoding SHALL reflect it. A hook after encoding SHALL be able to inspect the encoded output. Callers changing a previously encoded message SHALL invalidate cached output before a send that needs the changed form.

#### Scenario: Add a field before encoding

- **WHEN** a pre-encoding hook adds a field to a fresh request and returns success
- **THEN** later hooks SHALL observe the field and the structured message emitted to the peer SHALL contain it

### Requirement: Endpoint capability membership

The endpoint SHALL expose separate local Accept, Allow and Supported lists as typed values. A fresh bare endpoint SHALL expose absence for each list. Membership SHALL compare whole tokens case-insensitively within the selected list. An absent list SHALL report false for membership.

#### Scenario: Inspect independent lists

- **GIVEN** a fresh endpoint with the token `Example` added only to Supported
- **WHEN** the caller checks Supported for `example` and Allow for the same spelling
- **THEN** Supported SHALL match and Allow SHALL be absent and report no match

### Requirement: Endpoint capability registration lifetime

Successful capability additions SHALL append the supplied tokens in order and keep their text independently of the input storage. Removing the supplying module SHALL leave those endpoint-level entries available. A new endpoint SHALL have its own lists.

#### Scenario: Release input and remove the supplying module

- **WHEN** a module adds Supported tokens `one` and `Two`, the caller overwrites the supplied text, and the module is removed
- **THEN** the endpoint SHALL still expose the tokens as `one` and `Two` in order

### Requirement: Endpoint capability capacity refusal

An addition that would exceed the capacity of an endpoint capability list SHALL report too many items without partially appending or removing entries.

#### Scenario: Addition exceeds the remaining capacity

- **GIVEN** a nonempty capability list with less available capacity than a proposed addition needs
- **WHEN** the caller submits that addition
- **THEN** it SHALL receive a too-many-items error and the prior list SHALL remain intact

### Requirement: Independent request construction from values

The value-input constructor SHALL form the request line and From, To and CSeq headers from the provided method, target and addresses. It SHALL keep an explicit Call-ID and CSeq number, generate a From tag, leave an untagged To untagged, and parse supplied Contact field parameters. It SHALL add a blank Via and the endpoint's default request headers, including Max-Forwards 70 under default settings, consistent with RFC 3261 §8.1.1.6.

#### Scenario: Explicit request identity and Contact

- **WHEN** the caller prepares an OPTIONS request with an explicit target, Call-ID and CSeq and a Contact carrying an expiration parameter
- **THEN** the prepared request SHALL preserve those inputs and the Contact parameter, use OPTIONS in CSeq, and expose an unfilled Via and Max-Forwards 70

### Requirement: Automatic request identity

The constructor SHALL supply a Call-ID when omitted and a CSeq number when automatic CSeq is requested. Independent value-input requests SHALL receive distinct nonempty generated From tags. Independently generated Call-IDs SHALL be distinct and nonempty. Omitting Contact and body SHALL leave them absent.

#### Scenario: Two independent requests with generated values

- **WHEN** the caller constructs two separate requests with automatic identity inputs and no Contact or body
- **THEN** they SHALL have separate nonempty From tags and Call-IDs and each SHALL carry a generated CSeq number with the request method
- **AND** neither request SHALL contain Contact or a body

### Requirement: Typed request input ownership

The typed constructor SHALL copy the target and the supplied From, To, Call-ID and optional Contact independently of their input storage. It SHALL retain existing From and To tags on the supplied typed headers and SHALL preserve the source values. Successful preparation through either constructor SHALL yield one caller-owned transmit reference.

#### Scenario: Retain typed fields after source release

- **GIVEN** typed request inputs in a caller scope with existing From and To tags
- **WHEN** the caller constructs a request and releases the input scope
- **THEN** the request SHALL retain its copied target, supplied headers and original tags through the returned transmit reference

### Requirement: Counted request text body

A supplied counted request text value SHALL become an independently owned `text/plain` body whose bytes match the supplied extent, including any embedded zero.

#### Scenario: Text with an embedded zero

- **WHEN** the caller supplies the counted bytes consisting of `a`, zero, and `b`, then overwrites the input storage
- **THEN** the prepared body SHALL retain the three original bytes as `text/plain`

### Requirement: Request preparation errors

The value-input constructor SHALL reject an invalid Request-URI with an invalid-target error. Invalid From, To or supplied Contact values SHALL yield an invalid-header error. These preparation failures SHALL produce no transmit object.

#### Scenario: Invalid target

- **WHEN** the caller provides a request target that is not a valid URI
- **THEN** preparation SHALL return an invalid Request-URI error and no transmit object

#### Scenario: Invalid address field

- **WHEN** the caller separately supplies an invalid From, To or Contact value with otherwise valid inputs
- **THEN** each attempt SHALL return an invalid-header error and no transmit object

### Requirement: Minimal response construction

From a valid received request, the response constructor SHALL produce an owned transmit object with the supplied status and reason, or the default reason if omitted. It SHALL independently copy From, To, Call-ID and CSeq together with every Via and Record-Route value in their respective order. It SHALL start with one caller-owned transmit reference and no body or Contact copied from the request. RFC 3261 §§8.2.6.1–8.2.6.2 and 12.1.1 supply the applicable role-specific wire requirements.

#### Scenario: Preserve response identity and routing fields after input release

- **GIVEN** a request with two Via values and two Record-Route values
- **WHEN** the caller prepares a response with a custom reason and releases the receive context
- **THEN** the response SHALL retain the custom reason and supplied status, all identity fields, and both ordered lists

### Requirement: Response To tag selection

For the supported ordinary requests, the constructor SHALL preserve a pre-existing To tag. For an untagged request, preparing 100 Trying SHALL leave To untagged. Preparing an ordinary final response to an untagged request with a populated top Via branch SHALL supply a nonempty To tag. When responding as a stateless UAS, equivalent requests SHALL receive the same To tag for the corresponding final response, as required by RFC 3261 §8.2.7.

#### Scenario: Preserve an existing To tag

- **WHEN** the caller prepares a 486 response to a request with a To tag
- **THEN** the response SHALL retain that tag

#### Scenario: Initial request and two response statuses

- **GIVEN** a valid request with no To tag and a valid populated top Via branch
- **WHEN** the caller independently constructs 100 and 486 responses
- **THEN** the 100 SHALL have no To tag and the 486 SHALL have a nonempty To tag

### Requirement: Stateless request transport submission

The stateless request sender SHALL use the SIP routing capability to select the destination and prepare the top Via for the chosen transport. In the verified default IPv4 UDP profile, an initially blank Via SHALL be filled with the published sent-by address and port, UDP, a branch beginning with `z9hG4bK`, and bare `rport`. The top Via identity follows RFC 3261 §§8.1.1.7 and 18.1.1.

#### Scenario: Send an independent request over UDP

- **GIVEN** a prepared request with a blank Via and a literal IPv4 peer reached by UDP with default send settings
- **WHEN** the caller submits the request statelessly
- **THEN** the peer SHALL receive a request with the chosen UDP identity, the published source address and port, a magic-cookie branch, and bare `rport`

### Requirement: Stateless structured send completion

An accepted stateless structured submission SHALL make transport completion available to a supplied callback. For the verified immediate UDP request and response sends the callback SHALL run inline with the original token, endpoint, transmit object and positive byte count. Resolution MAY delay completion beyond submission. A completed accepted send SHALL consume the submitted reference while preserving any separately retained reference. The completion concerns local transport submission.

#### Scenario: Immediate UDP success with retained ownership

- **GIVEN** a prepared request or response with one separately retained transmit reference and a completion callback
- **WHEN** immediate UDP submission succeeds
- **THEN** the callback SHALL run before submission returns with the original token and submitted object and the number of bytes sent to transport
- **AND** the independently retained reference SHALL remain available to the caller

#### Scenario: Deferred resolution of an accepted request

- **GIVEN** a request whose location provider delays completion
- **WHEN** the caller submits the request and later completes resolution successfully to a UDP peer
- **THEN** the send completion SHALL follow the resolution and SHALL use the calling token

### Requirement: Synchronous stateless request rejection

A request with a TEL target and no Route SHALL fail submission synchronously with a missing-route-set error. The caller SHALL retain the submitted transmit reference and no completion SHALL run.

#### Scenario: Submit a TEL request without a route

- **WHEN** the caller attempts to send a prepared TEL request with no Route and supplies a callback
- **THEN** submission SHALL return missing route set, the callback SHALL remain uncalled, and the original transmit reference SHALL remain owned by the caller

### Requirement: Accepted request resolution failure

For an accepted stateless request whose location provider reports failure and supplies no addresses, the send callback SHALL report the negative resolver status and indicate that continuation is unavailable. The submission status expresses admission to the send flow.

#### Scenario: Provider returns no destination

- **GIVEN** an installed provider that reports a selected failure and no addresses
- **WHEN** a request is accepted for stateless sending
- **THEN** the callback SHALL receive the negative resolver status and no continuation opportunity

### Requirement: Local candidate retry permission

For an accepted stateless request with an ordered candidate list whose first candidate requires unavailable TCP and whose second has usable UDP, the first failure SHALL be reported to the callback with a negative transport error and an opportunity to continue. The sender SHALL attempt the next candidate only if the supplied callback leaves continuation enabled in this profile.

#### Scenario: Callback allows the alternate candidate

- **WHEN** the first candidate cannot be sent and the callback leaves continuation enabled
- **THEN** the next UDP candidate SHALL be attempted and its successful send SHALL be reported

#### Scenario: No permission to continue

- **WHEN** the caller repeats the failing first-candidate fixture with a callback that clears continuation and separately with no callback
- **THEN** neither attempt SHALL send to the second candidate

### Requirement: Stateless response transport selection

The response sender SHALL accept a prepared response route or calculate it from the receive context using SIP routing. For IPv4 UDP with no `maddr`, an immediate symmetric route selected by `rport` SHALL send from the receiving socket to the actual peer. For IPv4 UDP with both `rport` and `maddr` absent, the sender SHALL use the calculated host route. The sender SHALL retain the prepared Via order and annotations. See RFC 3261 §18.2.2 and RFC 3581 §4.

#### Scenario: Send using the immediate route

- **GIVEN** a valid IPv4 UDP request received with bare `rport` and no `maddr` whose prepared response route identifies the receiving socket and actual peer
- **WHEN** the caller submits the response with that route
- **THEN** it SHALL leave from that local socket for the actual peer address and port

#### Scenario: Calculate the route from the receive context

- **GIVEN** an IPv4 UDP request with no `rport` or `maddr` whose sent-by port differs from the peer's actual port
- **WHEN** the caller submits the prepared response using that receive context
- **THEN** the destination SHALL use the advertised port on the received host

### Requirement: Combined stateless response preparation and sending

The combined response operation SHALL prepare the requested status, add any supplied extra fields and body, and submit the response to the calculated destination. It SHALL leave the caller's source header list intact.

#### Scenario: Send with an additional field and body

- **WHEN** the caller responds to an ordinary UDP request through the combined operation with a chosen status, one extra field and a counted body
- **THEN** the peer SHALL receive the chosen status, field and exact body at the calculated destination
- **AND** the source header list SHALL remain intact

### Requirement: Counted raw endpoint transmission

Raw endpoint sending to an explicit transport socket destination or a supported SIP URI SHALL transmit the counted bytes, including embedded zero bytes. For the verified IPv4 UDP and TCP profiles the operation SHALL bypass structured SIP transmit hooks.

#### Scenario: Raw UDP data with an embedded zero

- **GIVEN** an endpoint with structured request and response transmit hooks and an IPv4 UDP receiver
- **WHEN** the caller sends counted raw bytes containing an embedded zero to the explicit UDP destination
- **THEN** the receiver SHALL obtain precisely the supplied extent and the structured transmit hooks SHALL remain uncalled

### Requirement: Explicit raw transmission completion

An explicit raw send that succeeds immediately SHALL return success and SHALL leave the completion callback uncalled. A raw send pending establishment of an IPv4 TCP connection SHALL return pending and notify the supplied callback once after completion under polling, with the original token and a positive byte count for success.

#### Scenario: Immediate raw UDP send

- **WHEN** a raw send to an explicit IPv4 UDP destination succeeds immediately
- **THEN** it SHALL return success and SHALL invoke no completion callback

#### Scenario: New TCP connection

- **WHEN** a raw send to an explicit IPv4 TCP destination is pending connection establishment and the caller polls through successful completion
- **THEN** submission SHALL report pending and the callback SHALL report the original token and the byte count once

### Requirement: Raw SIP URI location and inline completion

Raw submission to a valid SIP URI SHALL use the endpoint's location capability. In the tested immediate IPv4 UDP literal profile, a supplied completion callback SHALL run inline with the original token and byte count. A TEL URI without a SIP route SHALL be rejected immediately with missing route set and no callback.

#### Scenario: Raw destination with a numeric SIP URI

- **WHEN** the caller sends raw bytes using a numeric IPv4 SIP URI with an explicit UDP port and the send completes immediately
- **THEN** the receiver at that port SHALL receive the bytes and the supplied callback SHALL report completion once before submission returns

#### Scenario: Unsupported raw TEL destination

- **WHEN** the caller uses a TEL URI for raw sending without a SIP route
- **THEN** the operation SHALL return missing route set and SHALL invoke no callback

### Requirement: Deferred raw URI completion

A deferred provider SHALL receive the requested SIP URI host, transport and port. Raw sending SHALL support returning acceptance before resolution and SHALL use the bytes counted at submission. If a callback is supplied, a successful UDP send SHALL report the caller token and byte count once. Resolution failure without a destination SHALL suppress transmission and SHALL report the caller token and negated error once when a callback is supplied.

#### Scenario: Preserve submitted bytes through deferred location

- **GIVEN** an application location provider that delays a UDP result until after submission and a supplied completion callback
- **WHEN** the caller submits a raw SIP URI send, overwrites the input bytes, and then completes resolution to the peer
- **THEN** the peer SHALL receive the original counted bytes
- **AND** the callback SHALL report the original token and byte count once after resolution

#### Scenario: Deferred location rejects the target

- **GIVEN** a raw URI submission with a completion callback
- **WHEN** the delayed provider reports an error without a destination
- **THEN** the callback SHALL receive the original token and the negative error once and no datagram SHALL be sent
