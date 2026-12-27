## MODIFIED Requirements

### Requirement: Serialize publication requests through native outcomes

A client SHALL serialize PUBLISH through final response or timeout. Provisional responses SHALL preserve the active operation. A bounded FIFO SHALL be enabled by default and distinguish immediate and queued admission. Acceptance SHALL transfer one reference and provide one terminal outcome. Rejection SHALL preserve the caller's reference. Callers SHALL serialize separate clients for the same Request-URI.

#### Scenario: Reject a second send while a provisional response is pending

- **WHEN** another operation is submitted with queueing disabled after a provisional response for the outstanding PUBLISH
- **THEN** submission SHALL report busy and preserve the caller-owned reference

#### Scenario: Dispatch queued publications in order

- **WHEN** a refresh and then a queued modification complete with new usable tags
- **THEN** each completion callback SHALL return before the next queued request is sent
- **AND** each request SHALL use the condition valid at dispatch and keep its submitted body, headers and expiry
- **AND** a queued conditional request without a usable tag SHALL report a local failure without transmission

## ADDED Requirements

### Requirement: Report publication completion and native timeout

An accepted operation SHALL identify its client, caller token and operation in completion. It SHALL preserve a received SIP final's code, reason and response. A native Timer F result SHALL report 408 with no response and successful local processing. A local send failure after acceptance SHALL report a local error and no peer response. A 423 SHALL preserve Min-Expires when present and SHALL leave the expiry preference and retry decision to the caller.

#### Scenario: Separate local and received results

- **WHEN** distinct operations time out, receive 408, receive 423 or fail during an accepted send
- **THEN** the local timeout SHALL have no response, peer finals SHALL preserve their response and the send failure SHALL carry its local error
- **AND** no automatic retry SHALL follow 423

### Requirement: Maintain usable publication grants when requested

An automatic positive usable grant SHALL schedule a bodyless conditional refresh before its expiry, using current preference and configuration. Automatic completion SHALL distinguish a positive maintenance interval, a successful zero grant and an unspecified interval. Manual outcomes SHALL have no renewal interval. A failed automatic refresh SHALL schedule no new renewal from that outcome.

#### Scenario: Renew a short grant with changed preference

- **WHEN** a one-second positive grant succeeds and the client changes its expiry preference without changing the existing deadline
- **THEN** automatic renewal SHALL send before the lease expires, use the usable tag and request the latest preference
- **AND** positive success SHALL report the granted maintenance interval independently of the scheduled delay

### Requirement: Stop local publication maintenance without removing remote state

Preparing a manual request or a removal SHALL stop armed automatic refresh even when the draft is discarded. Close SHALL cancel local renewal, discard queued requests and suppress completion callbacks that have not yet started. Neither local action SHALL confirm remote removal or generate an unsolicited removal request.

#### Scenario: Close with outstanding work

- **WHEN** a client is closed with an outstanding and a queued request
- **THEN** a later peer response SHALL produce no pending publication callback or queued transmission

#### Scenario: Discard a prepared removal

- **WHEN** a client with an active lease prepares removal and releases the draft
- **THEN** the existing remote grant SHALL remain effective and no automatic refresh or removal SHALL be sent

### Requirement: Continue PUBLISH with applicable Digest credentials

The client SHALL have its own Digest session, support live delegation and restore local credentials when delegation is cleared. A handled 401 or 407 SHALL continue using a fresh native transaction with incremented CSeq and unchanged publication identity, values, condition and content. It SHALL complete only with the continuation's final outcome. An unhandled challenge SHALL preserve its received status and response and report a local authentication failure.

#### Scenario: Continue a conditional modification

- **WHEN** an applicable delegated proxy challenge is received for a modification
- **THEN** a new native attempt SHALL send Proxy-Authorization and preserve its body, Content-Type and condition
- **AND** the client's own Digest session SHALL remain independently accessible
