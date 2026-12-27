# sip-event-publication Specification

## Purpose
Define the SIP PUBLISH client, its independent request identity and the lifecycle of the opaque condition identifying one publication.

## Requirements

### Requirement: Own independent publication configuration and drafts

The client SHALL retain its endpoint, callback, caller token, event package, resource, publisher and recipient independently of input storage. It SHALL reject malformed address input. Preparation SHALL return an editable unsent bodyless PUBLISH with one Event and a PUBLISH CSeq, using an independently generated Call-ID and native fresh Via branch, without a default Contact.

#### Scenario: Prepare after the caller reuses the input buffers

- **WHEN** a caller supplies distinct resource, publisher and recipient addresses and then reuses those buffers
- **THEN** the prepared PUBLISH SHALL preserve their original independent values
- **AND** preparation SHALL leave the request unsent and available for application content

### Requirement: Select publication wire content by operation

Initial publication SHALL carry state and Content-Type with no condition. Modification SHALL carry replacement content and exactly one condition. Refresh SHALL be bodyless and conditional. Removal SHALL be bodyless and conditional and send Expires zero. Other operations SHALL carry the configured positive Expires or omit it when unspecified. The client SHALL reject conditional dispatch without a live usable tag.

#### Scenario: Send independent forms using the current tag

- **WHEN** an active publication submits a modification, refresh and removal in separate operations
- **THEN** each request SHALL use the current tag for its own operation
- **AND** only modification SHALL carry a body and only removal SHALL necessarily carry Expires zero

### Requirement: Preserve publication route and header configuration

Configured Route fields SHALL retain input order and use native SIP routing. PUBLISH SHALL remain out of dialog and disregard response To tags, Contact and Record-Route for later routing. Replacing configured headers SHALL replace their occurrence list independently of caller storage. Request-only headers SHALL affect just that draft. A transport-specific Via override SHALL apply only to its associated transport and restore ordinary Via on clearing.

#### Scenario: Preserve route and Via scope after a tagged response

- **WHEN** an independent PUBLISH receives a tagged response and the caller later sends a conditional request using another transport
- **THEN** the request SHALL retain configured routing and an untagged To
- **AND** the transport override SHALL apply only if its associated transport is selected

### Requirement: Manage a usable publication lease

A non-removal 2xx SHALL establish a lease only with exactly one valid opaque SIP-ETag and a positive Expires bounded by the requested duration, when present. The grant SHALL determine local lifetime independently of the expiry preference. Updating that preference SHALL affect later preparations without changing an existing lease or renewal deadline. Expiration, successful removal and zero grant SHALL make the condition unusable.

#### Scenario: Apply one shorter grant without changing the next preference

- **WHEN** a publication requests 90 seconds and receives a valid tag with Expires 60
- **THEN** its lease SHALL use 60 seconds
- **AND** the next default request SHALL still ask for 90

### Requirement: Report incomplete and rejected publication results

An incomplete or ambiguous 2xx SHALL preserve the peer result in completion without establishing a usable lease. A missing SIP-ETag on a conditional success SHALL invalidate the previous tag. A received 412 SHALL invalidate the rejected condition without sending a retry. Continued publication SHALL require explicit initial intent and a state body.

#### Scenario: Reject the old condition and publish only when requested

- **WHEN** the current operation receives 412 and the caller later initiates a fresh publication with a body
- **THEN** the rejected condition SHALL never be sent again
- **AND** completion SHALL expose the matching 412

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
