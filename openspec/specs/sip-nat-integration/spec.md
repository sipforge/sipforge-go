# sip-nat-integration Specification

## Purpose
Carry application-supplied UDP publication and observable SIP address information independently of socket and Contact policy.

## Requirements

### Requirement: Publish the application UDP endpoint

An attached UDP transport SHALL keep its actual bound address and port and supply the application publication as default Via sent-by. An explicit override on the selected transport SHALL take precedence. REGISTER SHALL preserve the application-selected Contact independently. The application remains responsible for external reachability of its published address.

#### Scenario: Compare socket, Via and Contact

- **WHEN** a caller attaches an IPv4 or IPv6 UDP socket with a separate publication and sends REGISTER
- **THEN** the packet SHALL originate at the bound endpoint and carry the published Via and separate Contact
- **AND** a configured override SHALL replace the default Via of a later request

### Requirement: Replace publication on retained socket restart

A successful serialized retained-socket restart accepting a replacement publication SHALL use it for subsequent default Via sent-by. The socket bind endpoint and the independently chosen Contact SHALL continue to govern the actual packet source and registration binding.

#### Scenario: Send after restart

- **WHEN** the application replaces publication and sends REGISTER after retained-socket restart
- **THEN** Via SHALL use the replacement and the packet source and Contact SHALL use their independent values

### Requirement: Expose registrar mapping observations

A REGISTER result SHALL expose the top Via received address and numbered rport reported in a matched response when present. Each observation SHALL be available independently of the borrowed message. It SHALL leave subsequent application publication and Contact policy intact.

#### Scenario: Observe a mapping differing from the configured publication

- **WHEN** a matched REGISTER response supplies a different received address and rport
- **THEN** the result SHALL expose both values and later REGISTER traffic SHALL continue to use the application settings

### Requirement: Route symmetric responses independently of publication

For a unicast UDP request with bare rport and no maddr, the response SHALL include received and rport for the actual source and SHALL return to it from the receiving bound endpoint.

#### Scenario: Receive a request whose sent-by differs from the true source

- **WHEN** a UDP transport with external publication receives the request from an endpoint different from Via sent-by
- **THEN** the peer SHALL observe the real source reflected in Via and receive the response from the bound endpoint

### Requirement: Carry full ICE media descriptions

The SIP-facing INVITE usage SHALL accept and emit full Pion-readable SDP in either role. The full description SHALL preserve ICE candidate values and order, credentials, options, media IDs, endpoints and RTCP multiplexing. A partial candidate list SHALL retain its explicit completion state.

#### Scenario: Carry external candidate data on an offered or delayed exchange

- **WHEN** peers exchange full Pion SDP containing host, server-reflexive or relay candidates and an optional completion marker
- **THEN** the observed SDP on both sides SHALL preserve candidate attributes, media fields and completion status

### Requirement: Project effective ICE per media section

The full SDP ICE profile SHALL resolve each credential using its media-level value when present and the session-level default otherwise. An enabled ICE section SHALL require both effective credentials. Candidate inspection SHALL expose an owned ordered snapshot. An explicit session-level completion property SHALL apply to all participating media.

#### Scenario: Override credentials for one section

- **WHEN** a caller inspects a description with default credentials and a media override
- **THEN** each section SHALL expose its own effective pair, including any independently inherited credential

### Requirement: Apply ICE answer fallback independently

The media profile SHALL omit ICE-only attributes when preparing an answer to a non-ICE offer. An answer without ICE SHALL end ICE use for the exchange. An explicit media mismatch SHALL disable ICE on its section and preserve other negotiated sections. The input descriptions SHALL retain their original contents.

#### Scenario: Accept with fallback

- **WHEN** the application prepares a full answer to an offer with no ICE or receives an answer with an explicit mismatch
- **THEN** the prepared answer SHALL use ordinary media fields and the applicable mismatched section SHALL have no enabled ICE

### Requirement: Compare effective full SDP generations

The profile SHALL compare retained ICE streams between full descriptions from the same sender. Moving the same effective credentials between scopes SHALL preserve the generation. Restarting an active stream SHALL require both effective credentials to change.

#### Scenario: Change one stream while moving scope on another

- **WHEN** one retained stream changes both effective credentials and another moves its existing pair to a different scope
- **THEN** only the stream with the changed pair SHALL start a new generation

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

### Requirement: Scope Trickle INFO to eligible dialog branches

Eligibility SHALL require the branch's SIP option evidence, directional willingness and readiness. Allow INFO alone SHALL provide no eligibility. Reliable progress SHALL make the offerer eligible, while the answerer SHALL wait for matching PRACK. INFO SHALL leave SIP acknowledgment and full offer and answer obligations in force.

#### Scenario: An INFO arrives before PRACK

- **WHEN** an admissible INFO arrives while a reliable bodyless 183 is outstanding
- **THEN** the matching PRACK and the full SDP answer SHALL remain required
- **AND** other forks SHALL retain their independent eligibility

#### Scenario: Establish media from an offerless INVITE

- **WHEN** an offerless INVITE receives its first reliable non-failure response
- **THEN** it SHALL convey a full offer and consume the full answer in PRACK or ACK

### Requirement: Confirm early readiness after unreliable progress

Upon tagged unreliable progress to an offered INVITE, the offerer SHALL immediately confirm with its initial candidate list. The answerer SHALL repeat the provisional response from T1 with doubled intervals until the corresponding in-dialog request or final response. The final success SHALL repeat an unreliable answer unchanged unless the reliable exchange completed.

#### Scenario: Confirm an early dialog with empty initial candidates

- **WHEN** the tagged provisional response arrives before the offerer gathers a candidate
- **THEN** the offerer SHALL send the confirming fragment without waiting for gathering
- **AND** the admitted in-dialog request SHALL stop the matching unreliable replay

#### Scenario: Preserve previously delivered candidates

- **WHEN** the final success repeats an earlier answer after candidate INFO
- **THEN** the repeated answer SHALL leave previously applied candidate effects intact

### Requirement: Carry application INFO using ordinary transactions

The INVITE usage SHALL expose in-dialog INFO preparation with explicit headers and a counted body, receiving disposition and final transaction outcome. A matching retransmission SHALL use normal response replay without repeating application delivery. INFO SHALL leave the dialog target unchanged.

#### Scenario: Deliver an ordinary application payload

- **WHEN** the application sends INFO containing its own headers and body
- **THEN** the receiver SHALL see the exact branch and contents and the sender SHALL observe its own final

### Requirement: Frame and acknowledge the Trickle ICE package

Trickle ICE INFO SHALL carry a single trickle-ice Info-Package token without parameters or Recv-Info, and application/trickle-ice-sdpfrag with Info-Package disposition. A valid eligible fragment SHALL receive 200 independently of external ICE processing. If the receiver has not announced willingness it SHALL send 469 with the current set, including an empty field when needed. An unsuitable MIME type SHOULD receive 415. The response SHALL carry no package body.

#### Scenario: Reject an unannounced package without ending the dialog

- **WHEN** the peer sends the package after local withdrawal
- **THEN** the SIP transaction SHALL return 469 with the current set and the dialog SHALL remain usable

### Requirement: Carry scoped candidate fragment attributes

A fragment SHALL consist of CRLF-delimited fragment attributes and pseudo media lines without full SDP session headers. The encoded candidate list SHALL follow its MID. Section identity SHALL derive from MID independently of order. When media data is unknown the pseudo line SHALL use audio, port 9, RTP/AVP and one format 0. Unknown extensions and pseudo media data SHALL leave existing negotiation intact.

#### Scenario: Report the second media stream independently

- **WHEN** a fragment describes media IDs in reverse order or supplies only the second media ID
- **THEN** each report SHALL apply to the existing media section identified by its MID

### Requirement: Apply fragments only to existing ICE generations

A fragment SHALL convey both ICE credentials at its applicable scope, reflecting media-level overrides. Stale credentials and unknown media IDs SHALL have no candidate or completion effect. Full descriptions SHALL select the current generation.

#### Scenario: Receive a stale fragment after restart

- **WHEN** an INFO describes old credentials after a new generation becomes current
- **THEN** neither candidate nor completion effects SHALL apply

### Requirement: Deliver cumulative candidates and completion in order

A same-generation report SHALL include previous ordered candidates before additions. The receiver SHALL suppress duplicates by IP, port, transport and component within the branch, generation and MID, including candidates from full SDP. Newly received candidates SHALL be delivered in received order. A valueless completion marker SHALL close the current scope until restart.

#### Scenario: Add candidates and close the generation

- **WHEN** a cumulative report repeats data before two additions and an end-of-candidates marker
- **THEN** the additions SHALL be delivered once, in received order, before closing the scope

### Requirement: Serialize and aggregate candidate reports

Each ICE agent SHALL have at most one Trickle ICE INFO transaction pending. Additional candidates gathered during pending UDP INFO SHALL aggregate into the next cumulative report under ordinary transaction timing.

#### Scenario: Gather during a pending transaction

- **WHEN** two additions arrive while INFO awaits its final response
- **THEN** the next admitted report SHALL include both additions in order

### Requirement: Preserve reported candidates in later full descriptions

A later full offer or answer during trickling SHALL include previously reported local candidates for the same generation. An updated offer SHALL advance its origin session version by one. The repeated provisional answer contract SHALL continue to apply.

#### Scenario: Update full SDP without changing ICE credentials

- **WHEN** another full offer is sent for a generation with previously reported candidates
- **THEN** it SHALL include those candidates and advance the origin version
