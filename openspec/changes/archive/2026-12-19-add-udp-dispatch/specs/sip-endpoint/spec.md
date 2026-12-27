## ADDED Requirements

### Requirement: Ordered endpoint receive dispatch

The endpoint SHALL visit applicable request or response hooks by ascending priority and registration order until handled. A manual traversal SHALL support an inclusive starting registration, an offset and an inclusive minimum priority. An invalid starting position SHALL return a lookup failure. Unhandled ingress without protocol handlers SHALL generate no response or forwarding, regardless of advertised capabilities.

#### Scenario: Dispatch, resume and leave a message unhandled

- **WHEN** a valid message reaches the endpoint or is manually dispatched from a valid position
- **THEN** the applicable hooks SHALL run in order and stop at the first handled result
- **AND** a missing starting registration SHALL invoke no hook
- **AND** a bare endpoint SHALL stay silent when no hook handles the message

### Requirement: Bounded retained receive state

A receive callback SHALL borrow a read-only SIP message and peer metadata. A frame hold SHALL retain the existing immutable backing within endpoint quotas without holding a transport. An owned receive clone SHALL copy read-only parsed values and metadata, retain the transport and clear module-private data.

#### Scenario: Hold or clone beyond the receive callback

- **WHEN** a caller holds a frame or clones the receive context before returning
- **THEN** both SHALL remain readable for their own lifetimes
- **AND** the clone SHALL be independently redispatchable while the endpoint is live
- **AND** failed retention SHALL leave the original borrow valid

### Requirement: Structured UDP transmit phases

The endpoint SHALL visit request or response transmit hooks in descending priority with reverse registration order for ties. Pre-encoding hooks SHALL see the selected destination and transport and may edit the message. Post-encoding hooks SHALL inspect the resulting counted bytes. A hook error SHALL stop later hooks and reject emission.

#### Scenario: Edit, inspect and veto an explicit send

- **WHEN** a pre-encoding hook adds a field
- **THEN** subsequent hooks and the final encoding SHALL observe the edit
- **AND** if an applicable hook vetoes the attempt, subsequent hooks SHALL be skipped and no datagram SHALL be sent
