## ADDED Requirements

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
