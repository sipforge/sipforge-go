## ADDED Requirements

### Requirement: Select local Trickle ICE participation

A session SHALL select disabled, supported or required local Trickle ICE policy. Required outgoing INVITE SHALL carry Require trickle-ice. Local support alone SHALL leave endpoint advertisement and package willingness under application control. Verification SHALL support unsent 420 with Unsupported trickle-ice when incoming required support is unavailable.

#### Scenario: Enable local processing before peer evidence

- **WHEN** an application enables local support and the peer omits trickle-ice signaling
- **THEN** local support SHALL be available and peer support and package willingness SHALL remain independent

### Requirement: Advertise the Trickle ICE SIP option

An explicitly advertising endpoint SHALL include Supported trickle-ice on INVITE and OPTIONS requests and responses. A session relying on provisioned peer support SHALL also require the option on its INVITE. With unknown support the application SHOULD provide a complete initial set for half trickle.

#### Scenario: Select a compatible initial profile

- **WHEN** the application prepares a proposal to an unknown peer using half trickle
- **THEN** its full initial candidate set SHALL remain suitable for ordinary ICE

### Requirement: Prepare initial full Trickle ICE SDP

Full Trickle ICE SDP SHALL include trickle in ice-options and a unique MID for every media section. An active ICE section awaiting its first candidate SHALL use port 9 and omit its rtcp destination attribute. These placeholders SHALL supply no mismatch evidence.

#### Scenario: Start before the first candidate

- **WHEN** the application prepares full SDP for an active section with no candidate in the full trickle profile
- **THEN** its MID SHALL be preserved and its advertised default media port SHALL be 9 with no separate rtcp endpoint

### Requirement: Negotiate directional Info Package willingness

An Info Package participant initiating an INVITE SHALL emit its Recv-Info set, including an explicit empty field when it accepts no package. Accepted present sets SHALL replace their prior values for that direction and branch. An omitted or rejected re-INVITE SHALL preserve the previous accepted values.

#### Scenario: Explicitly withdraw package willingness

- **WHEN** an accepted re-INVITE announces an empty receive set for a direction previously willing to receive trickle-ice
- **THEN** that direction SHALL become unwilling to receive the package

### Requirement: Maintain Recv-Info consistency across responses

An INVITE carrying Recv-Info SHALL receive the recipient's set in each reliable 18x and each 2xx. Every 18x or 2xx containing the field SHALL announce the same set for that branch. When the request omits the field its ordinary responses SHALL omit it. Inconsistent peer evidence SHALL preserve independent SIP acknowledgment obligations.

#### Scenario: Compare responses within a branch

- **WHEN** an unreliable 183 carrying a receive set and a successful final respond to an INVITE with Recv-Info
- **THEN** both responses SHALL announce the same recipient set
- **AND** a different fork MAY announce its own independent set
