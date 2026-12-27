## ADDED Requirements

### Requirement: Bounded registration and reusable operation identity

An internal socket service SHALL bound admitted registrations, pending operations and byte spans. An admitted registration SHALL own its socket and keep its identity through completion. An operation token SHALL identify at most one live occurrence across services and SHALL become reusable after its inline result or callback completes. Caller application state MAY be captured by completion closures.

#### Scenario: Acquire, reject and reuse identity (handoff network-io 10, 13)

- **WHEN** a caller attaches an owned socket and submits an operation token with a live buffer and completion closure
- **THEN** the result SHALL identify the registration and original operation
- **AND** an overlapping use of that token or a submission beyond the configured limits SHALL be rejected before I/O
- **AND** the token SHALL become reusable after result delivery

### Requirement: Inline and automatically completed transfers

An admitted inline transfer SHALL return its actual count and error without a completion callback. An admitted asynchronous transfer SHALL report pending and deliver exactly one completion without polling, even when ready at submission. Transfer results SHALL distinguish errors from byte counts, typed datagram peers and empty UDP from stream EOF.

#### Scenario: Inline send and pending receive (handoff network-io 11–12, 14–15)

- **WHEN** a caller submits a UDP send inline and requests a deferred receive for ready input
- **THEN** the send SHALL return its count without any later callback
- **AND** the receive SHALL complete once without further submissions or polling and report its peer and payload count

#### Scenario: Preserve stream progress under failure (handoff network-io 15)

- **WHEN** an active stream operation yields a nonzero count together with an error
- **THEN** its result SHALL keep the count and separate error
- **AND** an empty UDP packet SHALL still have a successful counted result and sender identity

### Requirement: Cancellable operation and ownership of establishment

Cancellation before an operation's dispatch claim SHALL interrupt or retire the operation and report one cancellation result. No second completion SHALL follow. Inline or pending accept SHALL transfer a distinct successful connection. UDP peer association SHALL permit destination-free writes. TCP connect SHALL keep the connect registration identity and transfer a connection only if successful. A connection whose result loses to cancellation SHALL be closed.

#### Scenario: Cancel a live receive and accept or dial a separate stream (handoff network-io 16–18)

- **WHEN** a blocked datagram operation is canceled and a separate connect or accept succeeds
- **THEN** the canceled operation SHALL deliver one canceled result and retire
- **AND** the successful stream result SHALL transfer one usable connection to its recipient
- **AND** context cancellation and connection refusal SHALL produce a terminal failure without transferring a handle

### Requirement: Retirement and registration-local callback policy

Retiring a registration SHALL stop admission, interrupt work and close its socket. Completion and callback ownership SHALL be quiescent before retirement is reported done. Retirement SHALL be safe to initiate from a callback. Registrations SHALL inherit a default concurrency policy and support changing it for subsequent dispatch claims. Serialized callbacks within one registration SHALL avoid overlap while unrelated registrations can progress independently.

#### Scenario: Retire while completions are pending (handoff network-io 19–20)

- **WHEN** a caller closes a registration with a blocked operation or starts retirement from a callback
- **THEN** no new work SHALL be admitted and the socket SHALL be closed
- **AND** the registration SHALL report done after all its accepted work returns
- **AND** a serialized registration SHALL have no overlapping callbacks after its serialized policy takes effect
