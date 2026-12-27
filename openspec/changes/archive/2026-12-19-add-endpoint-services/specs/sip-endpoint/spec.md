## Purpose

Own SIP signaling services and local module and capability configuration within an endpoint.

## ADDED Requirements

### Requirement: Independent endpoint services and automatic progress

A live endpoint SHALL own its name, timer scheduler, I/O service and parser. An omitted name SHALL use the local hostname. Setup failure SHALL unwind acquired services. Admitted one-shot timers and I/O SHALL progress automatically, including timer cancellation, resource hold release and isolated shutdown of one endpoint.

#### Scenario: Exercise two independent endpoints (handoff sip-endpoint 1–6)

- **WHEN** a caller constructs two endpoints and submits a timer and a local receive without polling either endpoint
- **THEN** the live work SHALL progress and cancellation SHALL retire pending ownership
- **AND** closing the first endpoint SHALL leave the second's services live

### Requirement: Ordered module lifecycle and traversal protection

Endpoint module registration SHALL reserve a bounded unique identity, call optional load then start, and publish only after both succeed. Failed load SHALL skip start. Failed start SHALL leave the module unpublished without inline stop or unload. Removal SHALL exclude the module from new traversals, wait for current traversals, and call stop then unload. Failure SHALL permit a retry. Endpoint close SHALL stop modules in reverse receive order and then unload them in the same order.

#### Scenario: Register, retry removal and close (handoff sip-endpoint 8–12)

- **WHEN** a module is registered, used in a protected traversal, and then removed or left to endpoint shutdown
- **THEN** life-cycle hook ordering and module identity SHALL follow the module's admission and retirement state
- **AND** failed hooks SHALL remain observable and a failed explicit removal SHALL be retryable

### Requirement: Synchronous endpoint exit

Endpoint close SHALL stop admission, retire owned services and accepted work, and then call exit registrations synchronously in registration order. Each registration SHALL run once, including separate registrations of the same hook. Repeated close SHALL preserve the terminal result.

#### Scenario: Run ordered exit hooks (handoff sip-endpoint 7, 12)

- **WHEN** a caller closes an endpoint with ordered exit hooks including a repeated hook
- **THEN** those registrations SHALL run before close returns and observe unavailable services
- **AND** a fresh endpoint SHALL have no inherited hooks

### Requirement: Separate typed endpoint capabilities

The endpoint SHALL keep independent Accept, Allow and Supported lists, initially absent. Membership SHALL compare whole entries under ASCII folding. Additions SHALL own their text and append in order. A module's removal SHALL preserve them. An oversized addition SHALL fail without partially updating the list.

#### Scenario: Observe independent capability snapshots (handoff sip-endpoint 20–22)

- **WHEN** a caller registers two entries in one capability list then releases the input and removes the module
- **THEN** the original ordered entries SHALL remain accessible
- **AND** other lists SHALL remain independent and a rejected addition SHALL preserve existing values
