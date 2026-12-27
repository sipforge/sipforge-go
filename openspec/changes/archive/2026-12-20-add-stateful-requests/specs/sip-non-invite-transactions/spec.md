## ADDED Requirements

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
