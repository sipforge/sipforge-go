## ADDED Requirements

### Requirement: Active attachment and automatic receive chains

An active socket SHALL attach an owned registration and support binding an ephemeral UDP endpoint. Receive and accept chains SHALL start automatically and continue while their callback requests continuation. Callbacks MAY use application state in closures. A complete datagram SHALL report its payload and typed peer, and an error SHALL supply no packet. Each successful accept SHALL transfer a distinct stream independent of the listener.

#### Scenario: Continue and stop active input (handoff network-io 21–23, 26–28)

- **WHEN** a caller starts a UDP receive or TCP accept chain and allows one continuation
- **THEN** the chain SHALL deliver successive results with correct peer data and then stop when its callback declines continuation
- **AND** an error SHALL provide its cause and transfer no packet or connection

### Requirement: Stream remainder and terminal receive

An active stream chain SHALL preserve the remainder moved to the start of its buffer while reading further data. Data returned together with a stream error SHALL be delivered before the terminal status. EOF delivery SHALL include any saved remainder.

#### Scenario: Receive with saved bytes at EOF (handoff network-io 24–25)

- **WHEN** a TCP handler retains a suffix, receives more stream bytes and then encounters EOF
- **THEN** the next data result SHALL begin with the saved suffix
- **AND** the terminal result SHALL include any remainder saved by the preceding data callback

### Requirement: Active connect and counted sends

The active transport SHALL retain its identity across TCP establishment and deliver either one inline result or one pending completion. UDP sends SHALL preserve each datagram's local count. A whole stream send SHALL serialize active callbacks and complete after all bytes are locally accepted or report an error with actual progress. With partial writes selected, the configured registration-local callback policy SHALL apply.

#### Scenario: Complete or fail a whole stream write (handoff network-io 29–32)

- **WHEN** an active caller establishes a stream and sends a buffer whose first write accounts for only part of its bytes
- **THEN** a whole send SHALL continue in order and deliver its full count on success
- **AND** a later write error SHALL report failure with the actual partial count

### Requirement: Active close and delivery ownership

Closing an active socket SHALL stop admission and release its owned resource. An active callback SHALL be able to initiate close. Unclaimed receive callbacks SHALL be suppressed when close wins. A non-racing close with an outstanding send SHALL complete its single terminal cancellation before return. The operation identity and buffer SHALL remain live through that completion.

#### Scenario: Close around active callbacks (handoff network-io 33–35)

- **WHEN** close wins before an active receive dispatch claim or wins an outstanding send while no callback is running
- **THEN** the receive SHALL be suppressed and the admitted send SHALL deliver one canceled result before non-racing close returns
- **AND** shutdown initiated from a running callback SHALL complete without deadlocking that callback
