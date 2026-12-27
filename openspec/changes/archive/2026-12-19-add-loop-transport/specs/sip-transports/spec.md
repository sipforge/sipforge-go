## Purpose

Define transport metadata and delivery outcomes for SIP messages moving between prepared endpoint state and local or network receive paths.

## ADDED Requirements

### Requirement: Transport type metadata and lookup

Network transport types SHALL identify their address family, protocol name, properties and default SIP port. Protocol lookup SHALL accept ASCII case variants of supported network names. Loop and loop-datagram SHALL be distinct types.

#### Scenario: Query network and local variants

- **WHEN** a caller queries UDP, TCP and TLS IPv4 and IPv6 variants, local variants, and recognized or unrecognized protocol spellings
- **THEN** network variants SHALL preserve their family, protocol and properties
- **AND** UDP SHALL be datagram, TCP SHALL be reliable, and TLS SHALL be reliable and secure
- **AND** UDP and TCP SHALL default to 5060 and TLS SHALL default to 5061
- **AND** lookup SHALL recognize the registered network names and return unspecified for family-suffixed and unknown names

### Requirement: Explicit transport send outcomes

An explicit submission SHALL distinguish rejection, immediate local success and pending completion. A pending completion SHALL preserve the message's associated callback context and report a nonnegative local byte count and a distinct error. Inline outcomes SHALL return without invoking the send completion callback.

#### Scenario: Submit to an explicit transport

- **WHEN** the caller submits immediate or pending work to the selected transport
- **THEN** rejection SHALL keep the caller's prepared reference and deliver no receive or send completion callbacks
- **AND** admission SHALL transfer that reference before delivery
- **AND** pending completion SHALL deliver exactly one supplied callback with the associated send context

#### Scenario: Cancel a pending send or omit its callback

- **WHEN** cancellation wins before the local send result or the caller omits its completion callback
- **THEN** the endpoint SHALL retire the admitted work once and preserve any applicable result
- **AND** cancellation after a successful local result SHALL leave its deferred reflection eligible

#### Scenario: Reject a request without a wire-ready Via

- **WHEN** a caller submits a prepared request with an absent, empty or invalid Via
- **THEN** the submission SHALL reject before transfer
- **AND** the caller SHALL be able to correct the request and retry

### Requirement: Endpoint-owned datagram loop

An endpoint SHALL start a datagram loop with a borrowed startup handle and allow explicit retention while registered. It SHALL reflect encoded SIP on the same transport and endpoint by default. Local ingress SHALL expose its transport and the absence of a network peer.

#### Scenario: Reflect inline then withdraw the loop

- **GIVEN** a live endpoint and started default datagram loop
- **WHEN** the caller sends valid SIP and then retains the transport and withdraws it
- **THEN** reflection SHALL deliver the message before the successful send returns
- **AND** startup SHALL create no caller release obligation
- **AND** withdrawal SHALL prevent new acquisitions while existing ownership remains valid until release
- **AND** receive identity SHALL distinguish the selected loop from another loop on the same endpoint

### Requirement: Independent loop delivery controls

A datagram loop SHALL configure receipt and send completion delays independently or together. Setting a delay individually or changing discard and failure modes SHALL return the previous value. Discard SHALL suppress receipt while preserving successful sending. Simulated failure SHALL suppress receipt and honor the send completion timing.

#### Scenario: Apply independent delay and outcome controls

- **WHEN** the caller delays one side or both sides of a loop send
- **THEN** each effect SHALL occur inline or later according to its delay
- **AND** changes to individual options SHALL preserve the others
- **AND** discard and simulated failure SHALL produce the configured local results without reflecting the message
