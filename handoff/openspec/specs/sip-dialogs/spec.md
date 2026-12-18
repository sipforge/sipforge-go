# sip-dialogs Specification

## Purpose

Define dialog identity, routing, sequencing, usage dispatch and lifetime across SIP transactions. Define the prepared outputs of the associated proxy-facing helpers and the role conditions for forwarding those outputs.

## Requirements

### Requirement: Dialog identity lookup

The dialog service SHALL identify a dialog by Call-ID, local tag and remote tag under RFC 3261 §12. Call-ID comparison SHALL be case-sensitive. For incoming in-dialog requests the To tag identifies the local party and the From tag identifies the remote party. Lookup SHALL return absence for an unmatched identity.

#### Scenario: Look up a registered branch
- **GIVEN** a live dialog with a known Call-ID and local and remote tags
- **WHEN** the caller looks it up with all three values and separately with an unrelated remote tag
- **THEN** the complete identity SHALL retrieve the dialog and the unrelated identity SHALL miss.

### Requirement: Client dialog creation

With the user-agent service initialized, creation from ordinary SIP local and remote addresses SHALL generate a distinct nonempty Call-ID and local tag for each client dialog. The remote tag SHALL initially be absent. The dialog SHALL retain the supplied local Contact and initial target independently of the input storage. If omitted, Contact SHALL use the local URI and the initial target SHALL use the remote URI.

#### Scenario: Create independent client dialogs
- **WHEN** the caller creates one dialog with explicit Contact and target and a second without those inputs
- **THEN** the dialogs SHALL have distinct Call-IDs and local tags and no remote tags
- **AND** the first SHALL retain the supplied Contact and target after the input storage is released, while the second SHALL use the local and remote URIs respectively.

### Requirement: Client dialog URI errors

An ordinary invalid URI supplied as the local address, local Contact, remote address or initial target SHALL cause client creation to report invalid URI without yielding a dialog.

#### Scenario: Reject each invalid URI input
- **WHEN** the caller separately supplies an invalid URI in each of the four positions with all other inputs valid
- **THEN** each attempt SHALL report invalid URI and SHALL yield no dialog.

### Requirement: Client initial routes

Before its first send, a client dialog SHALL accept an ordered initial Route list. Prepared initial requests SHALL carry the values in the supplied order independently of the original list storage.

#### Scenario: Prepare with two preloaded routes
- **WHEN** the caller sets loose routes A and B in that order, releases their original storage and prepares the first request
- **THEN** the prepared request SHALL retain the initial target as its Request-URI and include A followed by B as Route values.

### Requirement: Initial untagged Trying response

An untagged 100 to the initial INVITE SHALL leave the client dialog's target and initial routes unchanged and its remote tag absent, consistent with RFC 3261 §§12.1 and 13.2.2.1.

#### Scenario: Receive 100 before establishment
- **GIVEN** an initial INVITE with a preloaded route list
- **WHEN** its matching untagged 100 arrives
- **THEN** the client SHALL retain the target and initial routes without establishing a tagged branch.

### Requirement: Early INVITE dialog establishment

A matching tagged 101–199 establishing an ordinary initial INVITE branch SHALL create an early dialog under RFC 3261 §§12.1.2 and 13.2.2.1. The client SHALL take the remote tag from To, target from Contact, and route set from Record-Route in reverse wire order. A public established indication in this phase SHALL leave the route set eligible for replacement on confirmation.

#### Scenario: Establish an early branch on 180
- **WHEN** a matching tagged 180 carries Contact C and Record-Route values A then B
- **THEN** the early branch SHALL use the response To tag, target C, and routes B then A
- **AND** its route set SHALL remain eligible for confirmation.

### Requirement: Confirming route set replacement

The first successful final establishing a client INVITE branch SHALL confirm the dialog, set its remote tag from To if not already established, set its target from Contact and derive the confirmed route set from the complete reversed Record-Route list. Confirmation of an early branch SHALL preserve its sequence history, consistent with RFC 3261 §§12.1.2 and 13.2.2.4 and verified erratum 4084.

#### Scenario: Confirm directly on 200
- **GIVEN** a client sent an initial INVITE with Call-ID I and local tag L and has received no tagged provisional for the branch
- **WHEN** a matching 200 carries remote To tag T, Contact C and Record-Route values A then B
- **THEN** lookup by Call-ID I, local tag L and remote tag T SHALL retrieve the confirmed branch
- **AND** its target SHALL be C and its routes SHALL be B then A.

#### Scenario: Replace the early route set
- **GIVEN** an early branch that has sent an in-dialog request and learned provisional routes A and B
- **WHEN** a matching 200 carries Contact D and Record-Route values C then E
- **THEN** the confirmed branch SHALL use target D and routes E then C and retain its accumulated sequence state.

#### Scenario: Confirm without Record-Route
- **GIVEN** an early branch with a nonempty route set
- **WHEN** its matching 200 lacks Record-Route
- **THEN** the confirmed route set SHALL be empty.

### Requirement: Client fork identity

A later successful response to the original INVITE with a distinct To tag SHALL notify the configured fork handler. A dialog created for that response SHALL share the original Call-ID and local tag, use its own remote tag and Contact target, and derive its own reversed route set from the response. Registered branches SHALL remain independently searchable within the same dialog set.

#### Scenario: Establish a second successful branch
- **GIVEN** a confirmed branch with remote tag A
- **WHEN** a successful response for the initial INVITE arrives with remote tag B and the fork handler creates its dialog
- **THEN** each tag SHALL retrieve its own dialog under the shared Call-ID and local tag
- **AND** the second dialog SHALL use its response's target and routes without changing the first.

### Requirement: Server dialog creation

Creating a server dialog from a valid untagged initial INVITE SHALL adopt its Call-ID and remote CSeq, its To as local party, and its From including tag as remote party. The service SHALL generate the local tag. An omitted local Contact SHALL default to the To URI. A supplied local Contact SHALL preserve its URI and parameters.

#### Scenario: Initialize from an incoming INVITE
- **WHEN** the caller creates server dialogs for independent valid untagged INVITEs, with an explicit Contact for one and no explicit Contact for the other
- **THEN** each SHALL expose its incoming identity and remote CSeq with a generated local tag
- **AND** the explicit Contact SHALL be preserved and the default Contact SHALL use the To URI.

### Requirement: Server route set establishment

A server dialog SHALL establish its remote target from the initial request Contact and retain the request's Record-Route values in wire order under RFC 3261 §12.1.1. Its initial stateful 200 SHALL carry the dialog's local To tag, local Contact and the original Record-Route values and parameters in order.

#### Scenario: Mirror two Record-Route values
- **WHEN** a server responds successfully to an initial INVITE carrying Contact C and Record-Route values A and B
- **THEN** the dialog SHALL use target C and routes A then B
- **AND** the 200 SHALL contain A then B with their parameters, the local Contact and the local To tag.

### Requirement: Server dialog creation hold

Successful server dialog creation SHALL associate the received request and its server transaction with the dialog and return a temporary hold. The caller SHALL release that hold after setup.

#### Scenario: Inspect the initial associated transaction
- **WHEN** a server creates a dialog from an initial INVITE
- **THEN** the received request and associated server transaction SHALL identify that dialog while the caller retains the temporary hold.

### Requirement: Dialog request preparation

A prepared dialog request SHALL use the selected method, dialog Call-ID, local URI and tag as From, remote URI and tag as To, and current target and route list. Automatic preparation SHALL use the current local CSeq. Preparation with an explicit CSeq SHALL use that value without advancing the dialog counter. Wire routing SHALL follow the SIP routing capability and RFC 3261 §12.2.1.1.

#### Scenario: Inspect sequence values before submission
- **GIVEN** a confirmed dialog whose next local CSeq is N
- **WHEN** the caller prepares one OPTIONS with automatic CSeq and another with an explicit value M
- **THEN** their prepared CSeq numbers SHALL be N and M respectively and the next dialog value SHALL still be N.

### Requirement: Ordinary dialog request submission

Stateful submission of an ordinary dialog INVITE or OPTIONS SHALL place the dialog's current local CSeq on the wire and advance the counter by one. The outgoing message and client transaction SHALL identify their dialog. Supplied transaction-user context SHALL be available to its designated module in the transaction callback.

#### Scenario: Submit OPTIONS with an explicit preparation sequence
- **GIVEN** an OPTIONS prepared with sequence M, distinct from the current dialog sequence N
- **WHEN** the caller submits it with a module context
- **THEN** the peer SHALL receive sequence N, the next dialog sequence SHALL be N + 1 and the designated module SHALL see its context on the associated client transaction.

### Requirement: Dialog send ownership

Submitting a prepared request through the dialog send operation SHALL consume one transmit reference even if the operation reports failure. A caller that needs the message afterward SHALL retain a separate reference before submission.

#### Scenario: Inspect an independently retained request
- **GIVEN** a prepared dialog request with a separate caller-held reference
- **WHEN** the caller submits the request through the dialog
- **THEN** the send reference SHALL be consumed and the caller-held reference SHALL remain available.

### Requirement: Successful INVITE dialog ACK

Submission of ACK for an INVITE 2xx SHALL use the successful branch's dialog identity and routing, ACK as the method and the INVITE CSeq number. It SHALL use a Via branch distinct from the INVITE, preserve the original INVITE credentials when present, and send directly without creating a client transaction or advancing dialog CSeq, under RFC 3261 §13.2.2.4.

#### Scenario: Acknowledge separate successful branches
- **GIVEN** two confirmed branches of an INVITE carrying Authorization and Proxy-Authorization, with different To tags and independently learned targets
- **WHEN** the caller submits a separate success ACK for each branch
- **THEN** each ACK SHALL use its branch's tag and routing, the original INVITE credentials, and the original INVITE number with ACK as method
- **AND** neither submission SHALL advance the dialog sequence or create an ACK transaction.

### Requirement: Incoming dialog usage dispatch

A dialog SHALL allow modules to register usages with caller context. In the serial receive profile, ordinary requests SHALL reach those usages in ascending numeric priority. A handled result SHALL stop later receive callbacks. For an ordinary in-dialog non-ACK request the receive callback SHALL have access to the associated dialog and server transaction.

#### Scenario: Stop receive dispatch on a handled request
- **GIVEN** two registered usages and the lower numeric priority usage registered second
- **WHEN** a matching in-dialog OPTIONS arrives and that usage handles it
- **THEN** the lower numeric priority usage SHALL see the associated dialog and transaction first and the other usage SHALL receive no request callback.

### Requirement: Dialog usage state notifications

Short-circuiting usage receive dispatch SHALL leave the associated transaction's state notifications available to registered usages. In the observed serial profile, an initial-state associated server transaction can already be visible during the request callback, before the transaction processes the initial receive.

#### Scenario: Observe Trying after handled OPTIONS
- **GIVEN** two dialog usages with transaction state callbacks
- **WHEN** the first usage handles an in-dialog OPTIONS and the server transaction subsequently processes the initial request
- **THEN** both usage state callbacks SHALL receive the Trying notification even though only one usage handled the receive callback.

### Requirement: Incoming dialog sequence advancement

After transaction matching, the first ordinary in-dialog request when no remote CSeq exists SHALL establish the remote sequence from that request. A later new ordinary request with a higher CSeq SHALL advance the remote sequence. The change SHALL occur before usage receive dispatch and SHALL leave local CSeq unchanged. The advance SHALL permit gaps and survive a subsequent application rejection. A successful-response ACK SHALL leave remote CSeq unchanged. See RFC 3261 §12.2.2.

#### Scenario: Initialize the first incoming sequence
- **GIVEN** a dialog created by the client with a local sequence and no recorded remote sequence
- **WHEN** its first valid ordinary in-dialog request arrives after transaction matching
- **THEN** its usage SHALL see the request's CSeq as the remote sequence and the local sequence SHALL remain unchanged.

#### Scenario: Observe a sequence gap and rejected request
- **GIVEN** an established dialog with remote CSeq 53
- **WHEN** a new in-dialog UPDATE with CSeq 55 reaches the usage and is later rejected
- **THEN** the usage SHALL observe remote CSeq 55 and rejection SHALL leave it at 55.

#### Scenario: Receive an ACK for a success
- **WHEN** the matching dialog ACK is delivered to its usages
- **THEN** the remote CSeq SHALL remain unchanged.

### Requirement: Lower dialog sequence rejection

For a new ordinary request other than ACK or CANCEL, a CSeq lower than the dialog's current remote sequence SHALL cause 500 before usage dispatch under RFC 3261 §12.2.2. It SHALL leave the remote sequence, target and routes unchanged. ACK and CANCEL follow their respective dialog and transaction rules. Matching retransmissions follow the transaction capability.

#### Scenario: Reject an older OPTIONS on a new transaction
- **GIVEN** a dialog has accepted an ordinary request with CSeq 55
- **WHEN** a new matching-dialog OPTIONS with CSeq 51 arrives
- **THEN** the peer SHALL receive 500 and no usage receive callback SHALL run
- **AND** the sequence, target and route set SHALL retain their preceding values.

### Requirement: Confirmed dialog route stability

A confirmed dialog SHALL retain its route set when processing later in-dialog requests and responses, including target refreshes with Record-Route. Contact on a non-refresh exchange such as ordinary OPTIONS SHALL leave the remote target unchanged.

#### Scenario: Receive OPTIONS with alternate routing fields
- **WHEN** the client processes a successful in-dialog OPTIONS response with a different Contact and Record-Route
- **THEN** the dialog SHALL retain both its existing remote target and route set.

### Requirement: Incoming target refresh acceptance

Under RFC 6141 §4.6, a user agent processing an authenticated target-refresh request with Contact SHALL adopt the proposed remote target when sending a reliable provisional response, a 2xx, or an in-dialog request to the new target. If it sends an error before any such action it SHALL keep the previous target. A later error SHALL preserve a completed refresh.

#### Scenario: Accept or reject a proposed target
- **GIVEN** two independent dialogs receiving UPDATE with a new Contact
- **WHEN** one sends 200 and the other sends 488 without any prior action completing refresh
- **THEN** the first SHALL adopt the new Contact and the second SHALL retain the previous target.

#### Scenario: Keep a completed refresh after an error
- **GIVEN** an incoming re-INVITE with Contact whose target refresh was completed by a reliable provisional response
- **WHEN** a later final error is sent
- **THEN** the dialog SHALL retain the refreshed target.

### Requirement: Target refresh from a response

Under RFC 6141 §§4.7 and 4.9, a dialog SHALL adopt Contact when present in a reliable provisional or a successful final response to a target-refresh request. An unreliable provisional SHALL leave an existing target unchanged. Provisional reliability is the SIP mechanism defined by RFC 3262. Updating the target within an early dialog SHALL preserve its route set until confirmation of the establishing INVITE.

#### Scenario: Refresh a confirmed dialog on re-INVITE success
- **WHEN** an in-dialog re-INVITE receives a 200 carrying a changed Contact
- **THEN** the dialog SHALL use that Contact as the remote target while keeping its confirmed route set.

#### Scenario: Compare reliable and unreliable provisionals
- **GIVEN** existing dialogs with pending target-refresh requests
- **WHEN** one receives a reliable provisional with Contact and the other an unreliable provisional with Contact
- **THEN** only the dialog receiving the reliable provisional SHALL update its existing target.

#### Scenario: Refresh a target while the dialog is early
- **GIVEN** an early INVITE dialog with a route set and an in-dialog UPDATE
- **WHEN** the UPDATE receives a 200 with a new Contact and different Record-Route values
- **THEN** the dialog SHALL adopt the Contact and keep its existing routes pending confirmation of the INVITE
- **AND** its matching first INVITE 2xx SHALL establish the confirmed route set from that response.

### Requirement: Dialog lookup ownership

A borrowed lookup SHALL add no ownership. A successful retained lookup SHALL keep the dialog live until its temporary hold is released, subject to the lifetime of the hosting endpoint.

#### Scenario: Release the final temporary hold
- **GIVEN** a quiescent dialog with one usage session and one temporary hold from a retained lookup
- **WHEN** the caller releases the usage session and subsequently releases the hold
- **THEN** the dialog SHALL remain discoverable between the two releases and SHALL be absent after the last release.

### Requirement: Pending transactions retain a dialog

Releasing the last usage session SHALL permit retirement once pending transactions have finished cleanup and temporary holds have been released.

#### Scenario: Release the last usage while a transaction is pending
- **WHEN** the caller releases the last usage session while a dialog transaction still awaits cleanup
- **THEN** the dialog SHALL remain discoverable while the transaction is pending
- **AND** lookup SHALL miss once cleanup has finished and no holds remain.

### Requirement: Remote capability membership

The dialog SHALL query remote Accept, Allow and Supported independently of each other and of endpoint-local capabilities. A missing remote field SHALL yield unknown. A present field SHALL yield supported for a complete ASCII case-insensitive token match and unsupported otherwise. Token comparison SHALL preserve internal spacing.

#### Scenario: Compare a remote value and a local-only token
- **GIVEN** a dialog storing remote Accept with `application/sdp`, and an endpoint-local Supported token with no remote Supported field
- **WHEN** the caller queries remote Accept for `Application/SDP` and `application / sdp`, and queries remote Supported for the local-only token
- **THEN** the results SHALL be supported, unsupported and unknown respectively.

### Requirement: Remote capability updates

Updating remote capabilities from a message SHALL replace the stored values of each supplied Accept, Allow or Supported type, using its values across repeated fields. A strict update SHALL clear stored types absent from the message. A non-strict update SHALL retain absent types. Copied values SHALL survive release of the source message.

#### Scenario: Update repeated Supported fields without Allow
- **GIVEN** stored Allow and Supported each with an existing token
- **WHEN** the caller updates from a message carrying separate Supported fields for `timer` and `100rel` and no Allow
- **THEN** both new Supported tokens SHALL be available and the old Supported token SHALL be replaced
- **AND** Allow SHALL survive a non-strict update and SHALL be removed by a strict update using the same message.

### Requirement: Remote capability set and removal

Setting a typed remote capability field SHALL retain its values independently of input storage. Removing the field SHALL restore unknown for that type.

#### Scenario: Store and remove an Allow value
- **WHEN** the caller stores a typed Allow field for OPTIONS, releases its original storage and then removes the remote field
- **THEN** the query SHALL report supported before removal and unknown afterward.

### Requirement: Initial server remote capability

A server dialog created from an ordinary initial INVITE with a Supported field SHALL expose that field for remote capability lookup.

#### Scenario: Query an advertised timer token
- **WHEN** the server creates a dialog for an INVITE advertising `timer` in Supported
- **THEN** the new dialog SHALL report remote support for `timer`.

### Requirement: Dialog UDP transport binding

A dialog using an explicitly selected live UDP transport SHALL submit its subsequent ordinary UDP requests from that transport. Selecting a transport SHALL preserve the configured local Contact.

#### Scenario: Bind to the second of two UDP sockets
- **WHEN** a caller selects the second UDP transport and sends OPTIONS through the dialog
- **THEN** the peer SHALL observe the second transport as the packet source and the dialog SHALL retain its configured Contact.

### Requirement: Dialog Via sent-by override

An explicit dialog Via sent-by value SHALL apply only when its associated transport is selected. The dialog SHALL retain the value independently of caller input storage. Selecting a different transport or clearing the override SHALL use the selected transport's published address for Via sent-by.

#### Scenario: Select a matching transport then change and clear
- **GIVEN** an override associated with UDP transport A and a second transport B
- **WHEN** the caller releases the override input and submits requests on A, on B and on A after clearing the override
- **THEN** the respective top Via values SHALL use the override, the published address of B and the published address of A.

### Requirement: Proxy request copy and target

Preparing a forwarded copy of a valid ordinary request with default copy options SHALL preserve the method, Call-ID, CSeq, From, To, carried extension values, counted body and respective Route and Record-Route order. The copy SHALL use a supplied replacement Request-URI or retain the incoming Request-URI when omitted. Route preprocessing is a separate operation under RFC 3261 §16.4.

#### Scenario: Prepare a copy with a selected target
- **WHEN** the caller prepares a forwarding copy of an OPTIONS with multiple routes, a carried extension field and a body containing an embedded zero
- **THEN** the copy SHALL use the supplied target while preserving the ordered values, identity and full counted body
- **AND** the original request SHALL retain its original target.

### Requirement: Prepared proxy request Via

A prepared forwarded request SHALL prepend one Via carrying the supplied nonempty branch or the default branch calculated for that received request. Under the ordinary default copy profile the new Via SHALL leave sent-by, port and transport unset until transport preparation. The original Via values and their annotations SHALL follow in order.

#### Scenario: Prepend a supplied branch
- **GIVEN** a request with two incoming Via values
- **WHEN** the caller prepares it for forwarding with an explicit branch
- **THEN** the new top Via SHALL carry that branch and the two incoming Via values SHALL remain in order below it.

### Requirement: Default proxy branch reproducibility

The default branch operation SHALL generate a nonempty magic-cookie branch that is stable across independent copies of the same ordinary incoming request. In the verified distinct-input profile, otherwise equivalent requests with distinct incoming branches SHALL yield distinct generated branches. A prepared copy SHALL retain its branch independently of the received context.

#### Scenario: Compare default branches
- **WHEN** the caller derives branches for two copies of one request and for an independently originated request with a different incoming branch
- **THEN** the two copies SHALL produce equal magic-cookie branches and the independently originated request SHALL produce a different branch.

### Requirement: Proxy preparation hop count

Forwarding preparation SHALL decrement a positive incoming Max-Forwards value by one, including 1 to 0, and SHALL supply 70 when the field is absent. It SHALL preserve the original message.

#### Scenario: Prepare positive and missing budgets
- **WHEN** separate incoming requests contain Max-Forwards 1 and no Max-Forwards respectively
- **THEN** their prepared copies SHALL contain 0 and 70 respectively and the incoming messages SHALL remain unchanged.

### Requirement: Proxy forwarding eligibility

A proxy in the forwarding role SHALL evaluate the incoming Max-Forwards before preparing a forwarded request under RFC 3261 §16.3. An incoming value of zero SHALL prevent forwarding and normally yields 483 for a response-bearing request. The proxy MAY handle OPTIONS locally.

#### Scenario: Receive an initial zero hop budget
- **WHEN** a proxy receives an ordinary response-bearing request with Max-Forwards 0 and chooses no applicable local handling
- **THEN** the proxy SHALL send no forwarded request and SHALL return 483 under the ordinary role.

### Requirement: Proxy response top Via removal

Preparing a forwarded copy of a valid ordinary response with default copy options SHALL remove exactly the first Via value and preserve the remaining Via values and their annotations in order. The copy SHALL preserve the status, reason, dialog identifiers, Record-Route, carried extension values and counted body. The source response SHALL remain unchanged.

#### Scenario: Remove one Via value from a grouped field
- **GIVEN** a response containing three Via values, with the first two in the same comma-separated field
- **WHEN** the caller prepares the response copy for forwarding
- **THEN** it SHALL contain the second and third Via values in order, and the original response SHALL still contain all three.

### Requirement: Proxy copy ownership

Each successful request or response forwarding preparation SHALL yield one caller-owned transmit reference and SHALL emit no traffic by itself. The prepared message SHALL retain its copied fields and body after the received context and any replacement target storage are released.

#### Scenario: Release the forwarding inputs
- **WHEN** the caller creates a forwarded copy and releases the received context and any replacement target storage
- **THEN** the prepared transmit message SHALL remain readable through its owned reference without having been sent.

### Requirement: Proxy response forwarding boundary

A proxy forwarding a response SHALL forward according to the next Via after removing its own top Via. When no Via remains, it SHALL stop forwarding and apply the applicable local response handling under RFC 3261 §§16.7 and 16.11. A stateful proxy SHALL discard a response without a matching client transaction or with no remaining upstream server transaction under RFC 6026 §§8.2–8.3.

#### Scenario: Process a valid response with no upstream Via
- **GIVEN** a valid response accepted for processing whose sole Via belongs to the proxy
- **WHEN** the proxy removes that Via
- **THEN** it SHALL perform no upstream forwarding.
