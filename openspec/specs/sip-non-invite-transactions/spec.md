# sip-non-invite-transactions Specification

## Purpose
Define ordinary SIP transaction identity, endpoint matching, scoped access, client and server state transitions, transport replay, timeouts and retirement.

## Requirements

### Requirement: Endpoint-owned transaction registration

A configured endpoint SHALL own a fresh bounded transaction registry. Creation SHALL register ordinary client and server transactions in Null and preserve their roles, methods and CSeq values. Client creation SHALL preserve a supplied Via branch or add a unique magic-cookie branch. Registration alone SHALL send no request and notify no owner.

#### Scenario: Register separate client branches

- **WHEN** a caller registers two ordinary client requests without branches and a third with a supplied branch
- **THEN** the generated branches SHALL differ and the supplied branch SHALL be retained
- **AND** each transaction SHALL be discoverable without any wire submission

### Requirement: Ordinary transaction matching and owner delivery

Client responses SHALL match by top Via branch and CSeq method. Magic-cookie server requests SHALL match by top Via branch, sent-by and method. Feeding an initial server request SHALL transition to Trying and notify only its owner synchronously. Matched input SHALL follow the applicable client or server phase rules. An unmatched request SHALL pass the transaction stage. An unmatched response SHALL stop there without forwarding.

#### Scenario: Deliver matched and unmatched traffic

- **GIVEN** registered ordinary client and server transactions
- **WHEN** an eligible matching response and an initial matching request reach the transaction stage
- **THEN** the owners SHALL receive the messages with scoped transaction association
- **AND** a later matching message SHALL obey the repeat-delivery rules of its phase
- **AND** a new unmatched request SHALL reach later modules while an unmatched response SHALL be discarded

### Requirement: Scoped and retained transaction access

An opaque owned key SHALL distinguish role and method. Lookup SHALL acquire a scoped or retained reference atomically with registry membership. Retirement SHALL end new lookups while retained references preserve the Destroyed state. The endpoint SHALL own internal transaction lifetime.

#### Scenario: Retain a transaction through removal

- **WHEN** a caller finds and retains a transaction and the endpoint retires it
- **THEN** another lookup SHALL miss and the retained handle SHALL still expose Destroyed
- **AND** final release SHALL reclaim the internal lifetime once

### Requirement: Merged untagged server request detection

The endpoint SHALL identify an ongoing related server transaction when an untagged request shares the From tag, Call-ID and CSeq but has a different server transaction identity. A matching retransmission or a To-tagged request SHALL have no merged result.

#### Scenario: Distinguish a second branch from retransmission

- **WHEN** the caller queries the original request, a different branch with the same merge identity, and a request with an unrelated Call-ID
- **THEN** only the different branch SHALL identify the related ongoing transaction

### Requirement: Local transaction retirement

Local termination SHALL notify the transaction owner of the supplied status and retire the registry entry without a network response. Direct termination SHALL report Terminated before returning. A positive delayed retirement SHALL use automatic endpoint progress. Endpoint shutdown SHALL remove active entries, stop queued timers and join claimed callbacks.

#### Scenario: Retire an unsent client and a delayed server

- **WHEN** the caller terminates an unsent client directly and schedules positive delayed termination for a Trying server
- **THEN** the client owner SHALL observe its status during termination
- **AND** the server SHALL remain discoverable until its deadline and then notify its owner with the requested status
- **AND** neither retirement SHALL emit a SIP response

### Requirement: Ordinary client send and response states

An admitted initial client request SHALL enter Calling with a transmit event. A matching provisional SHALL be delivered to the response callback before the Proceeding notification. The first matching final SHALL stop retransmissions and be delivered before the Completed notification. A completed client SHALL absorb all later matching responses without ACK or deadline restart.

#### Scenario: Deliver provisionals and one final in order

- **WHEN** a client receives two provisional responses, a final, and later matching responses
- **THEN** each eligible response callback SHALL precede its corresponding state notification
- **AND** later responses in Completed SHALL produce no delivery or transmission

### Requirement: Ordinary client protocol timers

On unreliable transport the client SHALL resend the original request extent and destination on E, starting with T1 and doubling to T2 in Calling, then using T2 in Proceeding. Reliable transport SHALL omit E. Timer F SHALL retain its original TD deadline. A configured repeat limit SHALL cause local timeout at the next due retry once exhausted. K SHALL retain an unreliable completed client for T4 and apply zero wait for reliable transport.

#### Scenario: Timeout without a response on the wire

- **WHEN** F or the next due retransmission after the retry limit expires before a final
- **THEN** the client SHALL report a timer-caused local 408 without a received-response callback
- **AND** the endpoint SHALL transmit neither a SIP 408 nor an ACK

### Requirement: Ordinary server response states and replay

An initial matching request SHALL enter Trying. A repeated request in Trying SHALL have no new delivery or reply. Explicit eligible 100 responses SHALL enter or remain Proceeding, and the first final SHALL enter Completed. A matching retransmission SHALL replay the latest response extent in Proceeding, and on unreliable transport SHALL also replay it in Completed. A second final and periodic server retransmissions SHALL emit no extra response.

#### Scenario: Replay without resetting the completion clock

- **WHEN** a server sends a final and later receives a retransmitted request
- **THEN** it SHALL replay the original final without another state event or request delivery
- **AND** Timer J SHALL keep its initial deadline

### Requirement: Failed server response delivery

A response transport failure SHALL notify the owner and preserve the current server phase, replay and applicable deadline.

#### Scenario: Preserve the server phase after a failed replay

- **GIVEN** a server has completed after sending a UDP final
- **WHEN** a matching request retransmission triggers a failed response write
- **THEN** the owner SHALL receive a transport failure with the unchanged phase
- **AND** Timer J SHALL keep its initial deadline

### Requirement: Transaction timer configuration and retirement

The default transaction configuration SHALL provide T1 at 500 ms, T2 at 4 s, T4 at 5 s and TD at 32 s. Updating a timer with zero SHALL leave it unchanged. Each transaction SHALL retain its effective profile. Timer J SHALL use TD on UDP and zero on reliable transport. Normal client and server cleanup SHALL deliver Terminated then Destroyed with the final status.

#### Scenario: Configure T1 independently of TD

- **WHEN** a caller changes T1 and retains or sets a separate TD
- **THEN** new client deadlines and UDP server completion waits SHALL use TD
- **AND** reliable server completion SHALL have no positive protocol wait

### Requirement: Non-INVITE restrictions on wire responses

Only 100 SHALL be permitted as a provisional. A server SHALL send 100 at the nominal Timer E first-T2 threshold if it has sent no response by then. An unreliable server SHALL emit no 100 before that threshold. A reliable server MAY send it earlier. A wire 408 for a non-INVITE request SHALL be refused.

#### Scenario: Defer provisional response on UDP

- **GIVEN** a server transaction awaiting a final and default timers
- **WHEN** the default 3.5 second Trying threshold is reached without a sent response
- **THEN** the server SHALL send 100 and SHALL have sent no earlier provisional

### Requirement: Stateful submission ownership

An accepted direct transaction send SHALL transfer one prepared reference before local completion. Rejected sends SHALL preserve caller ownership. A separately retained reference SHALL remain independently available. Response retransmission SHALL reuse the frozen counted extent.

#### Scenario: Retain a caller reference through send

- **WHEN** a caller retains a second handle and an initial direct send is accepted
- **THEN** the transaction send SHALL consume only the submitted handle
- **AND** the retained message handle SHALL remain readable in its documented scope

### Requirement: Composite stateful response construction

An eligible composite response SHALL construct, register and submit the requested ordinary server final with copied optional reason, header and body values, preserving the original request's Call-ID and CSeq. Its optional server transaction access SHALL be scoped and identify the same transaction observed by inline owner events.

#### Scenario: Send and replay a copied UDP response

- **WHEN** a caller sends a 200 with a custom reason, an extra field and a counted body containing a zero
- **THEN** the peer SHALL receive those values with the request identity
- **AND** the caller's original values SHALL remain independent
- **AND** a duplicate during Completed SHALL receive the frozen response
- **AND** an opted-in protected callback SHALL see the transaction that reported Trying and Completed

### Requirement: One terminal stateful request completion

An admitted convenience request SHALL transfer its submitted reference and deliver its received final or terminal local outcome once. Provisional responses SHALL produce no convenience completion. The helper SHALL apply no extra protocol deadline.

#### Scenario: Complete after one provisional

- **WHEN** a peer sends 100 followed by 200 within the attempt's protocol deadline
- **THEN** the caller SHALL observe one completion with status 200 and associated received input
- **AND** the final callback's closure SHALL preserve its caller data

### Requirement: Eligible stateful candidate continuation

In the enabled ordinary UDP profile, a 503, transport failure or timeout after silence SHALL advance to an available alternate using a new transaction and Via branch. Method, Call-ID and CSeq SHALL remain unchanged. A timeout after a provisional SHALL complete locally without another attempt.

#### Scenario: Try another destination after 503 and after silence

- **WHEN** an eligible first destination answers 503 or remains silent through the local timeout
- **THEN** the alternate SHALL receive a request with the same method, Call-ID and CSeq and a fresh top Via branch
- **AND** the caller SHALL receive a single terminal result

### Requirement: Suppressed stateful candidate continuation

Disabled failover, a requested client transaction handle, a final other than 503, or a local preparation rejection SHALL suppress further protocol attempts in the convenience profile. A requested client handle SHALL transfer an owned transaction reference on admission.

#### Scenario: Complete with the first final

- **WHEN** the caller disables failover, asks for a transaction handle, or receives a 486
- **THEN** the original final SHALL complete the call once
- **AND** the alternate SHALL remain unused
- **AND** an optional client handle SHALL remain independently releasable

#### Scenario: Honor local transmit veto

- **WHEN** a module vetoes preparation of the initial request
- **THEN** the accepted convenience call SHALL complete with the local failure
- **AND** neither the selected peer nor an alternate SHALL receive the request

### Requirement: Scoped report for an active transport

A request can opt in to scoped access to its current transport during an active attempt. The report SHALL provide no transport before the attempt, after terminal completion, after releasing the report or without opt-in. Releasing the report SHALL leave the request active.

#### Scenario: Stop inspecting a pending UDP attempt

- **GIVEN** a pending opted-in UDP request
- **WHEN** the caller inspects and then releases the report
- **THEN** the first inspection SHALL identify the active transport and the next SHALL find it absent
- **AND** the request SHALL remain eligible to complete normally

### Requirement: Standalone transaction key and timer policy

The Go transaction package SHALL derive comparable wire keys and validate
timer profiles without an endpoint. Endpoint transactions SHALL use
the same policy for matching and for timer snapshots.

#### Scenario: Match the normalized server identity

- **WHEN** a caller supplies a typed top Via and a method for a server transaction
- **THEN** the key SHALL preserve method distinctions and canonicalize the branch, sent-by host and effective port using the accepted matching rules

#### Scenario: Update a timer profile

- **WHEN** a caller applies a partial timer configuration
- **THEN** omitted durations SHALL retain their previous values and invalid values SHALL be rejected

### Requirement: Live transaction ownership in the Go package

The Go endpoint SHALL use the transaction package as the owner of the
live transaction index, phase, serialized work selection and protocol
deadline decisions. Endpoint transport, callbacks and resource lifetime
SHALL be composed through the existing endpoint admission boundary.

#### Scenario: An endpoint dispatches live traffic

- **WHEN** endpoint traffic matches a registered INVITE or non-INVITE transaction
- **THEN** the transaction SHALL use its domain-owned record and event lane for the match and ordered delivery
- **AND** timer expiry, pending completions and retirement SHALL preserve the accepted protocol and callback ordering
