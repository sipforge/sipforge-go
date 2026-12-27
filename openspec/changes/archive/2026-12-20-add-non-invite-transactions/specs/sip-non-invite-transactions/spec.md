## ADDED Requirements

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

## MODIFIED Requirements

### Requirement: Ordinary transaction matching and owner delivery

Client responses SHALL match by top Via branch and CSeq method. Magic-cookie server requests SHALL match by top Via branch, sent-by and method. Feeding an initial server request SHALL transition to Trying and notify only its owner synchronously. Matched input SHALL follow the applicable client or server phase rules. An unmatched request SHALL pass the transaction stage. An unmatched response SHALL stop there without forwarding.

#### Scenario: Deliver matched and unmatched traffic

- **GIVEN** registered ordinary client and server transactions
- **WHEN** an eligible matching response and an initial matching request reach the transaction stage
- **THEN** the owners SHALL receive the messages with scoped transaction association
- **AND** a later matching message SHALL obey the repeat-delivery rules of its phase
- **AND** a new unmatched request SHALL reach later modules while an unmatched response SHALL be discarded
