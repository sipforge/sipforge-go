## ADDED Requirements

### Requirement: Initial client end and cancellation admission

Ending a pending outgoing initial INVITE SHALL accept a local cause. When the transaction has received no provisional response, the session SHALL defer its CANCEL and return no prepared request. The first eligible provisional response SHALL drive the deferred CANCEL. Once provisional progress exists, a local end SHALL prepare a matching CANCEL for explicit submission.

#### Scenario: Defer end before provisional progress

- **WHEN** an application ends a sent initial INVITE before any provisional response and the peer then sends 100
- **THEN** the end SHALL initially return no request and the session SHALL submit the matching CANCEL after that provisional response

#### Scenario: Prepare explicitly after Trying

- **WHEN** the received 100 has moved the outgoing transaction to provisional progress and the application asks to end
- **THEN** a matching, owned CANCEL SHALL be prepared and the session SHALL keep its signaling state

### Requirement: Cancel a pending invitation and settle on the INVITE outcome

A matching CANCEL SHALL receive 200 and cause a pending server invitation to send 487 and disconnect. The client SHALL remain active after the CANCEL response and disconnect on its INVITE's termination. The client SHALL preserve its local cause independently of the INVITE status. Failure ACK SHALL NOT create another session transition.

#### Scenario: End a ringing invitation

- **WHEN** a matching CANCEL reaches the server while the initial invitation is ringing
- **THEN** CANCEL SHALL receive 200 and INVITE SHALL receive 487
- **AND** the client SHALL record the local cause and the INVITE status separately

### Requirement: Initial success racing local cancellation

A successfully answered INVITE SHALL survive cancellation and SHALL receive its successful ACK. The session SHALL suppress a deferred CANCEL when the first response is successful. A subsequent end request MAY prepare BYE after acknowledgement.

#### Scenario: First response succeeds despite requested end

- **WHEN** the first response is 200 on an invitation with a locally deferred CANCEL
- **THEN** the client SHALL confirm through its ACK without sending CANCEL
- **AND** a later explicit end SHALL prepare BYE on that confirmed dialog

### Requirement: Local established session end

An application SHALL be able to prepare and submit an end request on a confirmed session. Local participation SHALL end when the client transaction accepts BYE. The session SHALL publish Disconnected on final settlement or timeout and report the local cause apart from the BYE status.

#### Scenario: Local cause differs from the BYE outcome

- **WHEN** an application submits BYE with a supplied local cause and the peer returns 200
- **THEN** participation SHALL end before the final
- **AND** Disconnected SHALL preserve the local cause and the transaction's status separately

#### Scenario: Expire an unanswered BYE

- **WHEN** an accepted local BYE receives no answer
- **THEN** the session SHALL publish Disconnected on its transaction timeout

### Requirement: Gate a server's orderly BYE on successful acknowledgement

A callee SHALL withhold a submitted orderly BYE after initial success until the matching ACK or the original 64 × T1 deadline. It SHALL remain Connecting while waiting, and a matching ACK SHALL publish Confirmed before sending the queued BYE.

#### Scenario: Submit server end before ACK

- **WHEN** the server submits its prepared BYE while Connecting and the matching ACK then arrives
- **THEN** the server SHALL publish Confirmed before transmitting BYE and Disconnected only after that operation ends

### Requirement: Process peer BYE on an established session

A valid matching peer BYE SHALL end local participation, return 200 and publish the established session's terminal state. An ordinary peer end SHALL carry cause 200.

#### Scenario: Peer terminates an established call

- **WHEN** either established endpoint receives a valid matching BYE
- **THEN** it SHALL send 200 and publish Disconnected

### Requirement: Select the primary successful fork

A session SHALL report distinct unclaimed early branches on the originating session, with each received response available in order. The first successful unclaimed branch SHALL establish the primary dialog. Configuring a branch notification alone SHALL NOT create additional sessions.

#### Scenario: Second ringing branch answers first

- **WHEN** branches A and B ring and B sends the first unclaimed 2xx
- **THEN** the originating session SHALL report both tags and confirm only through B's ACK

### Requirement: Acknowledge successful branches independently

Every successful initial branch SHALL support independent ACK and repeated ACK. An application's claimed branch SHALL remain separate from the primary session and its progress. A successfully acknowledged unwanted branch SHALL be sent BYE without retargeting the primary dialog.

#### Scenario: An independently owned early branch answers first

- **WHEN** an application takes early branch ownership and the branch sends a success and repeat
- **THEN** both successes SHALL be delivered with that dialog for acknowledgement without advancing the primary

#### Scenario: Abandon a late successful branch

- **WHEN** a second successful branch arrives after the primary confirmed and the branch is unwanted
- **THEN** ACK SHALL use that branch's dialog before BYE
- **AND** the primary SHALL preserve its own identity and state

### Requirement: Retire unfinished initial branches

The client SHALL retire remaining early branches after a non-success final of the initial INVITE, or when the original 64 × T1 deadline from first success expires. Repeated successes SHALL NOT extend the deadline. Caller-held references SHALL survive retirement.

#### Scenario: Complete one branch and leave another early

- **WHEN** A succeeds, repeats its success, and B stays early through the original 64 × T1 deadline
- **THEN** B SHALL retire and A SHALL remain confirmed

#### Scenario: Initial INVITE fails without success

- **WHEN** the initial attempt receives 486 after early branch creation
- **THEN** all remaining early dialogs of that attempt SHALL retire
