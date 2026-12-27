## ADDED Requirements

### Requirement: Owned forwarding request copy

Forwarding preparation SHALL produce an owned editable request with the original method, Call-ID, CSeq, participants, carried fields, ordered Route and Record-Route values and counted body. It SHALL use an independently copied replacement Request-URI when supplied and the original target otherwise. Preparation SHALL preserve the source and emit no traffic. Proxy route preprocessing is a separate operation.

#### Scenario: Copy a request with an explicit target and binary body

- **WHEN** a caller prepares an OPTIONS with multiple routes, a carried field and a body containing an embedded zero
- **THEN** the copy SHALL use the selected target and retain its original identity, ordered fields and full body after release of the source and replacement URI

### Requirement: Forwarded request branch and Via

Preparation SHALL prepend a Via with a supplied nonempty branch or a default magic-cookie branch. Its transport and sent-by SHALL be unset until transport preparation. The original Via values and annotations SHALL follow in order. The default branch SHALL be stable across copies of the same request and vary for independent requests with distinct incoming branches.

#### Scenario: Retain the proxy branch over transport preparation

- **WHEN** copies of one request receive the default branch and another copy is prepared with an explicit branch
- **THEN** the default values SHALL be equal, the explicit value SHALL be preserved, and all copies SHALL retain the original Via values below the new top entry

### Requirement: Forwarding hop eligibility and preparation

A zero incoming Max-Forwards SHALL prevent proxy forwarding and SHALL permit the caller to identify the ordinary 483 response. The application MAY handle OPTIONS locally. Preparation SHALL subtract one from a positive value and supply 70 when the field is absent. The source hop budget SHALL remain unchanged.

#### Scenario: Distinguish an exhausted request from its last allowed hop

- **WHEN** a proxy processes incoming requests with absent, one and zero Max-Forwards
- **THEN** the first two copies SHALL carry 70 and zero, and the already exhausted request SHALL produce no forwarding copy
- **AND** the proxy MAY use the ordinary response path for 483 when local handling does not apply

### Requirement: Owned forwarding response copy

Forwarding preparation SHALL produce an owned editable response after removing exactly the first logical Via value, including from a grouped field. The copy SHALL retain the ordered remaining Via values and annotations, status, reason, dialog identifiers, carried fields, Record-Route and counted body. The source SHALL remain unchanged and no traffic SHALL be emitted by preparation.

#### Scenario: Remove the first value of a grouped Via

- **WHEN** a response contains three Via values and the first two share one field
- **THEN** the owned copy SHALL retain the second and third values in order and the original SHALL still have all three

### Requirement: Upstream response forwarding boundary

An upstream forwarding operation SHALL use the next Via after removing the proxy's Via. When no Via remains it SHALL preserve the local handling outcome without forwarding. For a stateful proxy a response SHALL be eligible for upstream submission only if a matching client transaction and the corresponding upstream server transaction remain available.

#### Scenario: Retain a locally handled response

- **WHEN** an accepted response has only the proxy's Via
- **THEN** removing that Via SHALL leave no upstream target and SHALL emit no traffic

#### Scenario: Discard incomplete stateful correlation

- **WHEN** a stateful proxy receives a response with no matching client transaction or whose upstream server transaction is gone
- **THEN** no response SHALL be forwarded
