## Purpose

Define ordinary SIP transaction identity, endpoint matching, scoped access and retirement before non-INVITE retransmission and timeout state machines.

## ADDED Requirements

### Requirement: Endpoint-owned transaction registration

A configured endpoint SHALL own a fresh bounded transaction registry. Creation SHALL register ordinary client and server transactions in Null and preserve their roles, methods and CSeq values. Client creation SHALL preserve a supplied Via branch or add a unique magic-cookie branch. Registration alone SHALL send no request and notify no owner.

#### Scenario: Register separate client branches

- **WHEN** a caller registers two ordinary client requests without branches and a third with a supplied branch
- **THEN** the generated branches SHALL differ and the supplied branch SHALL be retained
- **AND** each transaction SHALL be discoverable without any wire submission

### Requirement: Ordinary transaction matching and owner delivery

Client responses SHALL match by top Via branch and CSeq method. Magic-cookie server requests SHALL match by top Via branch, sent-by and method. Feeding an initial server request SHALL transition to Trying and notify only its owner synchronously. An unmatched request SHALL pass the transaction stage. An unmatched response SHALL stop there without forwarding.

#### Scenario: Deliver matched and unmatched traffic

- **GIVEN** registered ordinary client and server transactions
- **WHEN** matching responses and retransmitted requests reach the transaction stage
- **THEN** their owners SHALL receive the messages with scoped transaction association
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
