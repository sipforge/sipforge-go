## Purpose

Define the SIP PUBLISH client, its independent request identity and the lifecycle of the opaque condition identifying one publication.

## ADDED Requirements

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

The client SHALL wait for a final response or timeout before another new request to that resource. Provisional responses SHALL preserve the outstanding operation. A rejected local submission SHALL leave the draft reference with the caller. Acceptance SHALL transfer one reference and provide one native result. Callers coordinating multiple clients for the same Request-URI SHALL serialize their publication sequences.

#### Scenario: Reject a second send while a provisional response is pending

- **WHEN** the client has received a provisional response for the outstanding PUBLISH
- **THEN** an overlapping request SHALL remain unsent and its rejected reference SHALL stay with the caller
