## ADDED Requirements

### Requirement: UDP transport pause modes

Pausing UDP SHALL suspend SIP admission for the transport. Retention mode SHALL leave the same bound socket available for scoped caller datagram I/O. Closure mode SHALL close the socket. Pausing SHALL wait for already claimed receives and release their socket operation reservations before completing.

#### Scenario: Pause a running transport

- **WHEN** the owner pauses an active UDP transport using either valid mode
- **THEN** a subsequent SIP send SHALL reject without transferring the prepared message
- **AND** only retention mode SHALL allow direct datagram access to the prior socket while paused
- **AND** a claimed receive SHALL finish before pause completes

### Requirement: UDP transport restart choices

A paused UDP transport SHALL permit restart on its retained socket, a fresh bind, or a valid supplied socket. Startup SHALL preserve the transport identity and family. Retained restart SHALL preserve publication when omitted. Replacement SHALL select publication from the new bind or explicit override. A replacement failure SHALL leave the previous paused state and caller ownership intact.

#### Scenario: Resume or replace a paused transport

- **WHEN** the caller restarts on a retained socket or supplies a valid replacement
- **THEN** SIP sending and receiving SHALL resume on the selected socket
- **AND** the actual local bind and published address SHALL describe the selected profile
- **AND** a previous retained socket SHALL close after successful replacement

### Requirement: UDP transition ownership and retirement

Pause and restart SHALL follow the transport's serialized lifecycle. A transition SHALL run outside transport callbacks and SHALL NOT allow a new socket to publish after endpoint closure wins. Restart SHALL wait for a claimed paused socket borrow without holding locks needed by that borrow. Endpoint closure SHALL interrupt active or detached sockets and drain admitted work.

#### Scenario: Restart during direct paused access

- **GIVEN** a direct read on the retained paused socket
- **WHEN** another goroutine starts a permitted restart
- **THEN** the restart SHALL wait for the direct read scope to return
- **AND** no new direct borrow SHALL begin once the restart has claimed the transition

#### Scenario: Retire during a socket transition

- **WHEN** endpoint closure races with a paused borrow or restart
- **THEN** existing owned sockets SHALL be retired and no additional transport admission SHALL succeed
- **AND** a rejected supplied socket SHALL remain with the caller
