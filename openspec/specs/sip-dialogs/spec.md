# sip-dialogs Specification

## Purpose
Define the identity, establishment, route set and retained lifetime of SIP dialog branches independently of the transactions that carry their messages.

## Requirements

### Requirement: Dialog identity and lookup

A dialog with a complete identity SHALL be indexed by case-sensitive Call-ID, local tag and remote tag. Incoming request lookup SHALL use To for the local tag and From for the remote tag. A wrong or absent identity SHALL miss.

#### Scenario: Look up a live dialog branch

- **WHEN** an incoming request and an explicit lookup supply the correct three values
- **THEN** both lookups SHALL identify the same dialog, and a change to any value SHALL prevent lookup

### Requirement: Client dialog preparation

Each new client dialog SHALL own unique Call-ID and local tag, initially absent remote tag, local party, remote party, local Contact and initial target. Omitted Contact and target SHALL inherit the local and remote URIs respectively. An invalid URI in any input position SHALL fail without creating a dialog.

#### Scenario: Prepare two independent client dialogs

- **WHEN** a caller supplies explicit Contact and target for one dialog and uses defaults for another
- **THEN** both SHALL own their inputs, unique identity and an absent remote tag, and each SHALL expose its respective Contact and target

### Requirement: Initial client route set and Trying

A client dialog SHALL accept an independently owned, ordered route set before the first INVITE submission. A prepared INVITE SHALL carry that route order and initial target. A matching 100 response SHALL leave the initial target, routes and remote tag unchanged.

#### Scenario: Keep preloaded routes through initial 100

- **WHEN** an INVITE prepared with initial routes A and B receives an untagged 100
- **THEN** its dialog SHALL retain the initial target, route order A then B and absent remote tag

### Requirement: Early and confirmed INVITE branches

A tagged 101–199 with Contact and matching Call-ID, From tag and INVITE CSeq SHALL establish an early branch using To, Contact and reversed Record-Route. The first matching 2xx SHALL confirm the branch, adopt Contact and replace the entire route set, including an empty set. Confirmation SHALL preserve accumulated sequences. Repeated 2xx SHALL leave established state unchanged.

#### Scenario: Replace an early route set on confirmation

- **WHEN** a previously early branch receives its first 2xx with a new Contact and no Record-Route
- **THEN** it SHALL become confirmed with the new target, an empty route set and its prior sequences

#### Scenario: Establish on first successful final

- **WHEN** the first establishing response is a matching 2xx
- **THEN** the confirmed branch SHALL become searchable under its three values and contain the response's target and reversed routes

#### Scenario: Ignore a final with a conflicting dialog identity

- **WHEN** a response reaches the original INVITE transaction key with another Call-ID, From tag or CSeq and a later valid 2xx arrives
- **THEN** the conflicting response SHALL leave the INVITE state and deadlines intact and the valid response SHALL still establish the branch

### Requirement: Forked client INVITE branch identity

A valid later 2xx to the initial INVITE with a new remote tag SHALL be available to the configured fork handler. A dialog created for that response SHALL share the Call-ID and local tag of the original INVITE, and own its remote tag, Contact and reversed route set independently.

#### Scenario: Establish a second successful branch

- **WHEN** a fork handler creates a branch for a distinct To tag
- **THEN** both tagged branches SHALL be independently searchable with their own targets and route sets

### Requirement: Server dialog establishment and association

Server creation for a matching untagged initial INVITE SHALL retain its Call-ID, From tag, To and From parties, Contact target, remote CSeq and Record-Route values in wire order. It SHALL assign a local tag, retain the supplied local Contact or default to the To URI and associate the dialog with the request and its server transaction. Creation SHALL return an owned temporary hold.

#### Scenario: Associate the initial receive and transaction

- **WHEN** a user creates a dialog for a valid initial INVITE
- **THEN** the receive context and transaction SHALL expose the same dialog with the incoming identity and the generated local tag

### Requirement: Server dialog response routing fields

An initial establishing INVITE response SHALL use the server dialog's local To tag and Contact and preserve original Record-Route values and parameters in wire order. A tagged provisional SHALL publish an early state, and the first accepted 2xx SHALL publish a confirmed state. Preparing or rejecting a response SHALL leave the state unchanged.

#### Scenario: Confirm with original Record-Route values

- **WHEN** an initial server INVITE with Record-Route values A and B receives an accepted 200
- **THEN** the wire response SHALL include A then B with original parameters, the local Contact and the dialog's local tag

#### Scenario: Reject changed parties before emitting an establishing response

- **WHEN** a prepared response changes the original From or To URI before submission
- **THEN** validation SHALL reject the changed identity with no wire output or dialog state change

### Requirement: Dialog holds and transaction lifetime

Successful retained lookup SHALL acquire ownership under registry protection. The scoped lookup operation SHALL lend access only for the callback. A pending associated transaction SHALL keep the dialog live through cleanup. A dialog SHALL leave lookup after its final owning hold is released or the endpoint closes.

#### Scenario: Keep a dialog searchable during transaction cleanup

- **WHEN** all application handles are released while an associated transaction is pending
- **THEN** the dialog SHALL remain discoverable until that transaction finishes cleanup and all retained lookup holds are released

### Requirement: Dialog request preparation and route selection

A prepared in-dialog request SHALL use the selected method, dialog participants and tags, Call-ID, target and ordered routes. Automatic preparation SHALL expose the current local CSeq. An explicit preparation sequence SHALL leave the dialog sequence unchanged. Submission SHALL apply the approved strict or loose SIP routing rules.

#### Scenario: Compare default and explicitly prepared requests

- **WHEN** a caller prepares two requests with automatic and explicit CSeq
- **THEN** their sequence numbers SHALL reflect the respective choices and the dialog sequence SHALL remain unchanged

### Requirement: Stateful dialog submission and ownership

Accepted ordinary dialog submission SHALL place the current local CSeq on the wire and advance the counter once. The request and its client transaction SHALL expose the dialog. The caller SHALL be able to supply context through its transaction callback. Rejection before admission SHALL preserve the caller's prepared send reference.

#### Scenario: Submit with a different prepared CSeq

- **WHEN** a prepared OPTIONS carries an explicit number and is accepted through its dialog
- **THEN** the peer SHALL receive the dialog's current number, the callback SHALL see its associated dialog, and the next number SHALL increase once

### Requirement: Dialog ACK of successful INVITE

An ACK for a matched INVITE 2xx SHALL preserve the original numeric CSeq and transmitted credentials while using the successful branch's parties, tags, target and routes. The ACK SHALL carry a new Via branch and go directly to transport. It SHALL preserve the dialog sequence and create no transaction.

#### Scenario: Acknowledge separate forked successes

- **WHEN** the caller submits ACK for two confirmed branches of the same INVITE
- **THEN** both ACKs SHALL carry the original credentials and CSeq with their own branch-specific tags and routes

### Requirement: Ordered dialog usages and transaction notifications

A new ordinary in-dialog request SHALL reach registered usages in ascending priority with access to the dialog and its initial server transaction. A handled result SHALL stop later receive callbacks. Registered usages SHALL receive transaction state notifications independently of receive handling.

#### Scenario: Stop after the first handled request

- **WHEN** the first of two usages handles an incoming OPTIONS and the server transaction accepts the initial request
- **THEN** only the first usage SHALL receive the request and both SHALL see Trying

### Requirement: Independent dialog sequence validation

After transaction matching, the first ordinary incoming request SHALL set the remote CSeq and a greater value SHALL advance it before usage dispatch, including gaps and later rejection. A smaller value on a new ordinary transaction SHALL produce 500 before dispatch. A new ordinary transaction with equal CSeq SHALL be eligible for dispatch with unchanged sequence. A successful-response ACK SHALL preserve the counter. ACK and CANCEL use their own matching rules.

#### Scenario: Process a higher CSeq before later rejection

- **WHEN** a new in-dialog request with a higher CSeq reaches a usage and is later rejected
- **THEN** the usage and later snapshot SHALL show the advanced remote CSeq and unchanged local CSeq

#### Scenario: Reject an older request and preserve routing

- **WHEN** a new ordinary request has a lower CSeq than the dialog's current remote sequence
- **THEN** the peer SHALL receive 500 before any usage receive callback, with unmodified sequence, target and routes

### Requirement: Stable confirmed dialog routing

Confirmed dialog routes SHALL remain unchanged when later in-dialog messages carry new Record-Route values. A non-refresh exchange SHALL preserve the current target when other Contact values are present.

#### Scenario: Process an OPTIONS response with different routing fields

- **WHEN** a successful OPTIONS carries alternate Contact and Record-Route
- **THEN** the dialog SHALL retain the existing target and route set

### Requirement: Independent remote capability fields

The dialog SHALL own remote Accept, Allow and Supported independently of endpoint capabilities. An absent field SHALL be unknown. A present field SHALL match a complete value under ASCII case folding and preserve internal spacing. Setting one typed capability field SHALL retain its own copy and clearing it SHALL restore unknown. Server creation SHALL copy initial remote capability fields.

#### Scenario: Carry initial remote support into a server dialog

- **WHEN** an initial INVITE advertises Supported with a timer token
- **THEN** the new server dialog SHALL report support for that token

#### Scenario: Distinguish remote capabilities from local ones

- **WHEN** a query uses different ASCII casing, different internal spacing or an endpoint-local token absent from the peer's fields
- **THEN** it SHALL report supported for the casing variant, unsupported for the spacing variant and unknown for the absent peer field

### Requirement: Replacement of remote capability lists

A dialog capability update from a message SHALL copy each supplied list across repeated fields and replace its previous values. A strict update SHALL clear absent fields. A non-strict update SHALL retain absent fields.

#### Scenario: Replace an advertised remote capability list

- **WHEN** a strict update supplies repeated Supported rows and omits the prior Allow field
- **THEN** both new Supported values SHALL match, previous Supported values SHALL be replaced, and Allow SHALL be unknown

### Requirement: Bound UDP flow and Via sent-by

Ordinary dialog submission SHALL use a selected live UDP transport when bound to it and preserve the dialog Contact. A supplied Via sent-by value SHALL be owned and apply only while its associated transport is selected. Clearing an override SHALL restore the selected transport's published address.

#### Scenario: Select two UDP flows with one override

- **WHEN** the caller submits on the overridden flow, another flow and the first flow after clearing the override
- **THEN** the packets SHALL use the selected sockets and respective Via values without changing Contact

### Requirement: Owned forwarding request copy

Forwarding preparation SHALL produce an owned editable request with the original method, Call-ID, CSeq, participants, carried fields, ordered Route and Record-Route values and counted body. It SHALL use an independently copied replacement Request-URI when supplied and the original target otherwise. Preparation SHALL preserve the source and emit no traffic. Proxy route preprocessing is a separate operation.

#### Scenario: Copy a request with an explicit target and binary body

- **WHEN** a caller prepares an OPTIONS with multiple routes, a carried field and a body containing an embedded zero
- **THEN** the copy SHALL use the selected target and retain its original identity, ordered fields and full body after release of the source and replacement URI

### Requirement: Forwarded request branch and Via

Preparation SHALL prepend a Via with a supplied nonempty branch or a default magic-cookie branch. Its transport and sent-by SHALL be unset until transport preparation. The original Via values and annotations SHALL follow in order. The default branch SHALL be stable across copies of the same request and vary for independent requests with distinct incoming branches.

#### Scenario: Retain the proxy branch over transport preparation

- **WHEN** copies of one request receive the default branch and another copy is prepared with an explicit branch
- **THEN** the default values SHALL be equal, the explicit value SHALL be preserved, and all copies SHALL retain the original Via values below the new top entry

### Requirement: Forwarding hop eligibility and preparation

A zero incoming Max-Forwards SHALL prevent proxy forwarding and SHALL permit the caller to identify the ordinary 483 response. The application MAY handle OPTIONS locally. Preparation SHALL subtract one from a positive value and supply 70 when the field is absent. The source hop budget SHALL remain unchanged.

#### Scenario: Distinguish an exhausted request from its last allowed hop

- **WHEN** a proxy processes incoming requests with absent, one and zero Max-Forwards
- **THEN** the first two copies SHALL carry 70 and zero, and the already exhausted request SHALL produce no forwarding copy
- **AND** the proxy MAY use the ordinary response path for 483 when local handling does not apply

### Requirement: Owned forwarding response copy

Forwarding preparation SHALL produce an owned editable response after removing exactly the first logical Via value, including from a grouped field. The copy SHALL retain the ordered remaining Via values and annotations, status, reason, dialog identifiers, carried fields, Record-Route and counted body. The source SHALL remain unchanged and no traffic SHALL be emitted by preparation.

#### Scenario: Remove the first value of a grouped Via

- **WHEN** a response contains three Via values and the first two share one field
- **THEN** the owned copy SHALL retain the second and third values in order and the original SHALL still have all three

### Requirement: Upstream response forwarding boundary

An upstream forwarding operation SHALL use the next Via after removing the proxy's Via. When no Via remains it SHALL preserve the local handling outcome without forwarding. For a stateful proxy a response SHALL be eligible for upstream submission only if a matching client transaction and the corresponding upstream server transaction remain available.

#### Scenario: Retain a locally handled response

- **WHEN** an accepted response has only the proxy's Via
- **THEN** removing that Via SHALL leave no upstream target and SHALL emit no traffic

#### Scenario: Discard incomplete stateful correlation

- **WHEN** a stateful proxy receives a response with no matching client transaction or whose upstream server transaction is gone
- **THEN** no response SHALL be forwarded

### Requirement: Complete an incoming dialog target refresh

Adopt the valid Contact from an accepted incoming target-refresh request when sending a reliable provisional response, a successful final or an in-dialog request to the proposed target. An error before completion SHALL preserve the previous target. A later error SHALL preserve a completed refresh. The dialog's ordered routes SHALL remain intact.

#### Scenario: Accept or refuse a proposed UPDATE target

- **WHEN** an in-dialog UPDATE proposes a new Contact
- **THEN** success SHALL adopt that Contact and a rejection before completion SHALL retain the previous target

#### Scenario: Preserve a Contact accepted in reliable progress

- **WHEN** a re-INVITE proposes a new Contact and its reliable provisional completes the refresh
- **THEN** a later non-success final SHALL keep the new Contact target and original routes

### Requirement: Receive dialog target refresh evidence

On receiving an eligible reliable provisional or a successful response to a target refresh, adopt its valid Contact when present. An ordinary provisional SHALL leave an existing target unchanged. An in-dialog request received on the proposed local target can complete an earlier outgoing refresh. Only the matching initial INVITE success can establish the confirmed route set for an early dialog.

#### Scenario: Receive reliable progress and a later error

- **WHEN** a valid negotiated reliable provisional carries a new Contact
- **THEN** PRACK and later eligible requests SHALL follow the refreshed target
- **AND** an ordinary provisional or later error SHALL keep that accepted target intact

#### Scenario: Preserve early routes during UPDATE

- **WHEN** an early UPDATE success returns a new Contact and a different Record-Route
- **THEN** subsequent early routing SHALL use the new Contact and the old route set
- **AND** initial INVITE confirmation SHALL use the route set from its own success

#### Scenario: Confirm after a peer already changed its early target

- **WHEN** an early peer completes an in-dialog target refresh and then returns a different Contact in the initial INVITE success
- **THEN** confirmation SHALL retain the early refresh target and use the route set from the INVITE success

### Requirement: Omit default Contact from an ordinary dialog MESSAGE

An ordinary MESSAGE prepared on a dialog SHALL omit the default dialog Contact. It SHALL preserve the current target, routes, dialog identity and local sequence contract.

#### Scenario: Prepare a MESSAGE with a saved dialog Contact

- **WHEN** a caller prepares MESSAGE on a confirmed dialog that has a stored local Contact
- **THEN** the prepared request SHALL have no Contact
- **AND** the stored local Contact SHALL remain available to the dialog

### Requirement: Associate initial REFER with native dialog handling

The dialog framework SHALL permit separate preparation and submission of initial REFER on an untagged client dialog with normal CSeq admission and native non-INVITE lifetimes. An accepting server SHALL be able to associate an initial REFER with a notifier dialog and confirm it with the written success response. Subscriber branches SHALL be able to establish from matching NOTIFY independently of the REFER final.

#### Scenario: Send REFER and establish a distinct report branch

- **WHEN** the application uses an untagged client dialog to submit REFER and accepts an early matching NOTIFY
- **THEN** the report SHALL establish its branch without changing the original call

### Requirement: Match and guard the replacement target

Replaces lookup SHALL match the exact Call-ID and recipient-oriented tags under ASCII case folding. A unique INVITE identity SHALL remain available through an owned guarded handle after successful verification. An absent, ambiguous or non-INVITE identity SHALL report 481. The ordinary dialog registry SHALL retain its exact identity matching rules.

#### Scenario: Match the tags without changing ordinary dispatch

- **WHEN** Replaces supplies equivalent tags with different ASCII spelling
- **THEN** the checker SHALL acquire the matching dialog while normal dialog dispatch retains its exact key rules

### Requirement: Standalone dialog identity and routing policy

The Go dialog package SHALL derive case-sensitive branch keys, copy dialog
snapshots independently, and produce route sets from the SIP record routes
without constructing an endpoint.

#### Scenario: Preserve dialog orientation and route order

- **WHEN** a caller supplies a dialog-forming message with Call-ID, party tags and Record-Route rows
- **THEN** the selected orientation SHALL preserve the exact tags and each route set SHALL follow the accepted client or server order

### Requirement: Live dialog branch ownership in Go

The Go endpoint SHALL use the dialog package for live branch storage,
lookup, sequence handling, usage ordering and replacement decisions.
The endpoint SHALL preserve one shared admission point for a dialog
and its associated transaction.

#### Scenario: An endpoint establishes or retires a branch

- **WHEN** endpoint traffic establishes, changes or retires a dialog branch
- **THEN** the branch state and index SHALL change atomically at the admission boundary
- **AND** sequences, usage callbacks and replacement lookup SHALL preserve their accepted behavior
