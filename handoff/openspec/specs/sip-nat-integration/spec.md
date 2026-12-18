# sip-nat-integration Specification

## Purpose

Define the SIP signaling boundary for externally supplied UDP publication and ICE data. The SIP transport, routing, registration and INVITE session contracts govern ordinary signaling. The application supplies address policy, external media results and Info Package behavior for the RFC 8840 profile. ICE connectivity, STUN and TURN transactions and RFC 5626 UDP flow maintenance are outside this capability. The interoperability reference uses Pion SDP v3.0.20, Pion ICE v4.2.7, Pion STUN v3.1.5 and Pion TURN v5.0.9.

## Requirements

### Requirement: External UDP publication

A SIP UDP transport SHALL accept an application-supplied published host and port, including an externally discovered mapping. It SHALL retain the distinct bound endpoint and apply its publication as default Via sent-by under the transport contract. An explicitly configured Via override still applies.

#### Scenario: Publish an external mapping on a supplied socket

- **GIVEN** an IPv4 or IPv6 UDP socket already bound by the caller and a mapping supplied for that socket
- **WHEN** the caller attaches the socket with the published address and sends a REGISTER without a Via override
- **THEN** the datagram SHALL originate from the bound endpoint
- **AND** its top Via SHALL identify the published host and port.

### Requirement: Independent Contact selection

The SIP signaling layer SHALL preserve the application-selected Contact independently of the UDP publication. Publication SHALL provide no guarantee of external reachability.

#### Scenario: Publish a different address from the registered Contact

- **WHEN** the caller supplies a published UDP endpoint and a separate REGISTER Contact URI
- **THEN** registration SHALL use the separately supplied Contact.

### Requirement: Publication replacement on retained UDP restart

A successful serialized transport restart retaining a socket and supplying replacement publication SHALL use the new host and port as the default Via of subsequent requests that select the transport. It SHALL retain the socket's bind endpoint and the separately configured Contact.

#### Scenario: Replace publication for later registration traffic

- **GIVEN** a UDP transport with an application-specified publication and Contact
- **WHEN** the caller successfully restarts it retaining the socket and supplies a different publication
- **THEN** a subsequent REGISTER without a Via override SHALL use the replacement publication in Via
- **AND** the bind endpoint and the configured Contact SHALL remain unchanged.

### Requirement: Registration mapping observations

The registration outcome SHALL expose the top Via received and rport values returned by the registrar when present. Reading those values SHALL leave application publication and Contact policy intact.

#### Scenario: Receive a registrar observation of a changed mapping

- **WHEN** a REGISTER response reports an address and port different from the configured publication
- **THEN** the application SHALL be able to inspect the returned observation
- **AND** subsequent REGISTERs SHALL retain the application configuration until the caller changes it.

### Requirement: Symmetric responses with an independent publication

UDP response routing SHALL apply the shared Via received and rport rules independently of the receiving transport's publication (RFC 3261 §18.2 and RFC 3581 §4).

#### Scenario: Respond to a source different from the request's Via

- **GIVEN** a receiving UDP transport with external publication
- **WHEN** a unicast request arrives with bare rport, no maddr and a sent-by endpoint distinct from its actual source
- **THEN** the response SHALL include received and rport for the observed source
- **AND** it SHALL go to that source from the receiving bound endpoint.

### Requirement: Full ICE SDP interoperability

In either INVITE role the SIP-facing interface SHALL accept valid full SDP serialized by Pion SDP and emit full SDP that Pion SDP can parse. Carriage SHALL preserve applicable media ordering, addresses, ports, protocols, media IDs, credentials, options, candidate semantics, RTCP multiplexing and completion.

#### Scenario: Carry complete external candidate data

- **GIVEN** Pion inputs with host, server-reflexive and relay candidates for a media section, including candidate data from an external TURN allocation
- **WHEN** offer and answer cross the SIP interface
- **THEN** both full documents SHALL remain Pion-readable with their applicable ICE attributes, default transport and candidate fields preserved.

#### Scenario: Carry a partial initial list

- **WHEN** a trickle-capable peer supplies full SDP containing a partial list without end-of-candidates
- **THEN** the receiving SIP interface SHALL expose that list without implying completion
- **AND** the emitted full SDP SHALL preserve the application-supplied candidate state.

### Requirement: ICE credential scope in full SDP

The media-facing profile SHALL apply session-level ICE credentials as defaults and use media-level credentials for a section when present. An ICE-enabled section SHALL have both effective credentials (RFC 8839 §§4.2.1, 4.2.5 and 5.4–5.6).

#### Scenario: Expose a media override

- **GIVEN** a full description with a default credential pair and an override pair on one section
- **WHEN** the description is associated with a media exchange
- **THEN** that section SHALL use its override pair while another section without an override SHALL use the defaults.

### Requirement: ICE fallback in the media profile

An accepting answer to a non-ICE offer SHALL omit ICE attributes. An answer without ICE support SHALL end ICE use for the exchange. An explicit ice-mismatch SHALL disable ICE on the marked section (RFC 8839 §§4.3.2–3).

#### Scenario: Accept an offer that lacks ICE

- **WHEN** an accepting endpoint receives a valid non-ICE offer
- **THEN** its full answer SHALL omit ICE attributes.

### Requirement: ICE generation change in full SDP

For a restart of a media stream, the media-facing profile SHALL supply a new username fragment and password in the full offer. Moving an unchanged effective pair between session and media scope SHALL retain the existing generation (RFC 8839 §4.4.1.1.1 and RFC 8445 §9).

#### Scenario: Restart only one stream

- **WHEN** a full restart offer changes both effective credentials for one stream and merely moves unchanged credentials to a different scope for another
- **THEN** only the stream with the changed pair SHALL start a new generation.

### Requirement: Local Trickle ICE controls

An INVITE session SHALL expose local support and requirement choices for trickle-ice. Requiring the option SHALL prepare Require carrying trickle-ice. Local support alone SHALL leave endpoint advertisement and package willingness to the application.

#### Scenario: Enable locally while the peer is silent

- **WHEN** the application enables local support and the peer omits trickle-ice signaling
- **THEN** the local support choice SHALL remain available
- **AND** it SHALL supply no evidence of the peer's support or willingness to receive packaged INFO.

### Requirement: Incoming required Trickle ICE option

An incoming INVITE requiring trickle-ice SHALL pass that extension check when local support is available. If unavailable, verification SHALL prepare a 420 response listing trickle-ice in Unsupported under the shared SIP extension contract.

#### Scenario: Require unavailable Trickle ICE support

- **WHEN** the INVITE requires trickle-ice and the local endpoint has no such support
- **THEN** verification SHALL prepare 420 with Unsupported identifying trickle-ice.

### Requirement: Trickle ICE SIP capability advertisement

An RFC 8840 participant SHALL advertise trickle-ice in Supported on INVITE requests and responses. It SHALL advertise the option in Supported or Require on OPTIONS requests and responses. When relying on provisioned peer support it SHALL also require the option on INVITE. With unknown support it SHOULD use half trickle with a complete initial set (RFC 8840 §§4, 5 and 10.6).

#### Scenario: Select a profile before knowing peer support

- **WHEN** the application sends an initial offer to a peer of unknown Trickle ICE capability
- **THEN** the initial candidate set SHOULD support an ordinary ICE exchange if the peer lacks trickle support.

### Requirement: Trickle ICE initial full description

A full trickle offer or answer SHALL signal trickle in ice-options and supply a mid for each media section. A section awaiting its first candidate SHALL use port 9 and omit the rtcp attribute. The placeholder alone SHALL cause no ICE mismatch (RFC 8840 §§4–4.1 and 6).

#### Scenario: Send before any candidate is available

- **WHEN** the profile prepares full trickle SDP for a media section awaiting its first candidate
- **THEN** it SHALL retain the media ID and use port 9 without advertising an RTCP destination
- **AND** a later valid same-generation INFO SHALL be able to carry the acquired candidates without changing the offer or answer.

### Requirement: Directional package willingness

An Info Package participant SHALL send Recv-Info in the initial INVITE, including an empty field when willing to receive no packages. The set SHALL include trickle-ice when willing to receive it. A new accepted set replaces the prior set for that direction and branch. Rejection of a re-INVITE restores the prior sets (RFC 6086 §§5.2.2–4).

#### Scenario: A re-INVITE withdraws package willingness

- **GIVEN** a peer has advertised trickle-ice in Recv-Info
- **WHEN** an accepted re-INVITE exchange replaces that announcement with an empty set
- **THEN** the peer SHALL be treated as unwilling to receive the package for that direction.

#### Scenario: Announce absence of receive willingness

- **WHEN** a participating sender has no acceptable Info Packages for an initial INVITE
- **THEN** it SHALL send an empty Recv-Info field.

### Requirement: Recv-Info response consistency

When an initial INVITE carries Recv-Info, the recipient SHALL return its receive set in each reliable 18x and 2xx. Every 18x or 2xx carrying the field, including an unreliable provisional carrying it, SHALL announce the same set. Ordinary provisional and successful responses SHALL omit the field if the corresponding request omitted it (RFC 6086 §5.2.3).

#### Scenario: Respond consistently to an explicit receive set

- **WHEN** an initial INVITE carries Recv-Info and the recipient sends an unreliable 183 carrying the field followed by a 200
- **THEN** both responses SHALL announce the same receive set.

#### Scenario: Respond to a request without package announcement

- **WHEN** an initial INVITE omits Recv-Info
- **THEN** its ordinary 18x and 2xx responses SHALL omit Recv-Info.

### Requirement: Trickle INFO dialog eligibility

The RFC 8840 profile SHALL send packaged INFO only once peer trickle support, the peer's current receive willingness and dialog readiness in that branch are established. Forked branches SHALL retain independent eligibility. Allow: INFO alone SHALL be insufficient (RFC 8840 §§4, 4.3 and RFC 6086 §4.2.1).

#### Scenario: Only one early branch announces willingness

- **WHEN** two branches establish early dialogs but only one has confirmed trickle support and advertised willingness for the package
- **THEN** packaged INFO SHALL be withheld from the other branch.

### Requirement: Early dialog with reliable provisional SDP

With a reliable provisional answer and confirmed package willingness, the offerer SHALL be eligible after receipt of that answer and the answerer after receipt of its matching PRACK, subject to the other eligibility requirements. For an offerless INVITE, the first reliable non-failure response SHALL carry a full SDP offer, answered in PRACK for a provisional response or ACK for a final response (RFC 8840 §4.3.1, RFC 3262 §5 and RFC 3261 §13.2.1).

#### Scenario: Establish readiness using reliable 183

- **GIVEN** a branch carrying the applicable reliable 183 answer and reciprocal willingness
- **WHEN** the offerer receives the answer and the answerer subsequently receives its PRACK
- **THEN** each party SHALL be able to trickle on that branch once its respective readiness condition is met.

#### Scenario: Carry full SDP for an offerless INVITE

- **GIVEN** an offerless INVITE on a branch eligible for Trickle ICE
- **WHEN** a reliable 183 is the first reliable non-failure response
- **THEN** the 183 SHALL carry the full SDP offer and the matching PRACK SHALL carry the full SDP answer
- **AND** an INFO fragment SHALL leave that SDP exchange pending until the full offer and answer have been exchanged.

### Requirement: Early dialog with unreliable provisional signaling

Under RFC 8840 §§4.3.2–3, the offerer after an eligible unreliable provisional answer SHALL immediately send INFO repeating its initial candidate list, including an empty list. The answerer SHALL repeat the unreliable provisional response starting at T1 with doubled intervals until it receives an in-dialog request from the offerer on that branch or sends the answer in a final 2xx.

#### Scenario: Prove early dialog readiness with an empty candidate set

- **GIVEN** the offerer proposed trickle with no initial candidates and receives an eligible unreliable provisional answer
- **WHEN** the parties establish readiness to exchange packaged INFO
- **THEN** the offerer SHALL send the confirming fragment without waiting for its first candidate
- **AND** the answerer SHALL stop provisional repetition on receiving the in-dialog request.

### Requirement: Early Trickle ICE before an SDP answer

With peer support and package willingness established, an unreliable tagged provisional response without an answer to an offered INVITE SHALL make that branch eligible at the offerer. The answerer SHALL apply the unreliable repetition and readiness rules on that branch. For reliable provisional signaling, INFO SHALL leave acknowledgment and readiness subject to matching PRACK and the reliable provisional contract (RFC 8840 §4.3.3 and RFC 3262 §§3–5).

#### Scenario: Exchange candidate reports before the answer

- **GIVEN** an offered INVITE with reciprocal package willingness and a tagged unreliable provisional response with no SDP answer
- **WHEN** the offerer receives that response and sends in-dialog INFO before the SDP answer
- **THEN** the answerer SHALL be able to receive the fragment and become eligible to send its own reports
- **AND** the outstanding SDP answer SHALL remain pending.

#### Scenario: Receive INFO while a reliable bodyless 183 awaits PRACK

- **GIVEN** an offered INVITE with a pending answer and a tagged reliable bodyless 183 on an otherwise eligible branch
- **WHEN** the answerer receives an in-dialog candidate INFO before matching PRACK while the INVITE remains pending
- **THEN** the 183 SHALL remain outstanding and follow reliable retransmission rules
- **AND** that INFO SHALL leave the answerer's PRACK readiness condition unsatisfied
- **AND** a later matching PRACK SHALL stop repetition and satisfy that readiness condition while the SDP answer remains pending.

### Requirement: Repeated unreliable provisional answer

When only an unreliable provisional answer was supplied, the final 200 SHALL repeat it unchanged. An offerer that processed the earlier answer SHALL disregard the repeated candidate data. If a matching reliable answer already completed the exchange, the negotiated reliable provisional contract applies (RFC 8840 §4.3.2 and sip-invite-extensions).

#### Scenario: Complete INVITE after new candidates arrived in INFO

- **GIVEN** the offerer applied an unreliable provisional answer and later received trickled candidates
- **WHEN** final 200 repeats the earlier answer
- **THEN** the repeated answer SHALL produce no new candidate delivery and SHALL leave the later candidate data intact.

#### Scenario: Complete the exchange with a later reliable answer

- **GIVEN** an ordinary provisional preview followed by a matching reliable answer on the same branch
- **WHEN** the reliable exchange completes offer and answer
- **THEN** the final 200 and ACK SHALL require no repeated SDP.

### Requirement: Application-driven INFO carriage

The SIP interface SHALL let the application prepare and send in-dialog INFO with explicit headers and a counted body. It SHALL expose the final transaction outcome to the sender and deliver the received headers, body and dialog context to the receiver for application disposition.

#### Scenario: Exchange candidate fragments as ordinary INFO transactions

- **GIVEN** a confirmed dialog or an eligible early dialog
- **WHEN** an application submits a Trickle ICE fragment and the peer responds
- **THEN** the receiving application SHALL have access to the fragment and transaction context
- **AND** the sending application SHALL observe the peer's final response separately.

### Requirement: Trickle ICE package envelope

The RFC 8840 profile SHALL send one Info-Package token, trickle-ice, with an application/trickle-ice-sdpfrag entity identified by Content-Disposition Info-Package. INFO SHALL omit Recv-Info, have no package-specific parameters for trickle-ice, and leave the remote target unchanged. Its response SHALL carry no package data (RFC 6086 §§4.2–4.3 and RFC 8840 §§10.4–7).

#### Scenario: Supplement an initial partial description

- **WHEN** the application provides a fragment supplementing previously offered Pion candidate data
- **THEN** the peer SHALL be able to identify the fragment from the package, disposition and media type
- **AND** full SDP inspection and offer/answer handling SHALL leave the fragment outside the full description exchange.

### Requirement: Trickle ICE INFO response

The receiving profile SHALL acknowledge a valid, eligible Trickle ICE INFO with 200 independently of external ICE processing. If the receiver did not advertise willingness for the package, it SHALL return 469 with its current Recv-Info set and retain the dialog. A generally supported media type unsuitable for this Info Package SHOULD yield 415 (RFC 6086 §§4.2.1–2 and RFC 8840 §4.4).

#### Scenario: Acknowledge a received candidate report

- **WHEN** the peer sends a valid eligible Trickle ICE INFO
- **THEN** the response SHALL acknowledge the SIP transaction without implying a successful connectivity check.

#### Scenario: Reject an unannounced package without ending the dialog

- **WHEN** a peer sends packaged INFO on a dialog where the receiver did not announce willingness for it
- **THEN** the receiver SHALL send 469 with its current Recv-Info set, including an empty field if needed
- **AND** the dialog SHALL remain usable.

#### Scenario: Receive a MIME type unsuitable for this package

- **WHEN** a peer sends an agreed Trickle ICE INFO with a generally supported media type unsuitable for this package
- **THEN** the receiving profile SHOULD respond with 415.

### Requirement: INFO transaction replay

A retransmission matching a retained transaction SHALL use the normal non-INVITE transaction behavior and SHALL cause no second application notification or candidate delivery (RFC 3261 §17 and RFC 8840 §10.9).

#### Scenario: Receive a duplicate datagram

- **GIVEN** a retained Trickle ICE INFO server transaction with a final response
- **WHEN** the same transaction is retransmitted on UDP
- **THEN** the receiver SHALL replay the applicable response with no repeated application delivery.

### Requirement: Trickle ICE fragment syntax and media selection

A fragment SHALL carry CRLF-delimited attributes and SHALL omit the full SDP session headers. Each section carrying candidates SHALL use a pseudo media line and identify its existing stream with mid immediately before the candidate list. Pseudo media parameters SHALL have no negotiation effect. Section selection SHALL use mid independently of fragment order (RFC 8840 §§4.4 and 9.2).

#### Scenario: Update an existing media section by identity

- **GIVEN** two offered media sections and their media IDs
- **WHEN** a fragment supplies only the second media ID, or presents both sections in reverse order
- **THEN** each update SHALL apply to its identified media section
- **AND** no new SDP offer or answer SHALL be created.

### Requirement: Pseudo media defaults and extension tolerance

When the sender does not know the corresponding SDP media-line values, it SHALL use `m=audio 9 RTP/AVP 0` for the fragment pseudo media line. A fragment receiver SHALL ignore unknown extension attributes and preserve the applicable media association (RFC 8840 §§4.4, 9.2).

#### Scenario: Carry candidates without knowing the negotiated media format

- **GIVEN** a known media ID and an unavailable corresponding SDP media line
- **WHEN** the sender supplies that media ID in a fragment
- **THEN** its pseudo media line SHALL use audio, port 9, RTP/AVP and a single format 0
- **AND** an unknown extension attribute SHALL leave the receiver's media association unchanged.

### Requirement: Trickle ICE fragment generation validation

A fragment SHALL convey both ICE credentials at the applicable session or media scope, including negotiated overrides. The receiver SHALL disregard candidate and completion effects for stale credentials or unknown media IDs. An INFO SHALL have no effect on generation selection (RFC 8840 §§4.4 and 9.2 and RFC 8838 §15).

#### Scenario: Receive an old generation after restart

- **WHEN** a valid fragment with the old credentials arrives after a new generation became current
- **THEN** neither its candidates nor its completion indication SHALL update the current media state.

### Requirement: Cumulative candidate ordering

For the same generation the Trickle ICE sender SHALL repeat previously conveyed candidates in order and append newly available candidates in each INFO. The recipient SHALL deliver new candidates in received order, suppressing repeats from full SDP and prior fragments by IP, port, transport and component within the dialog, generation and media section (RFC 8840 §4.4 and RFC 8838 §17).

#### Scenario: Receive a cumulative candidate list

- **GIVEN** an initial description carrying candidate A and a first fragment appending candidate B
- **WHEN** a later fragment repeats A and B before new candidates C and D
- **THEN** the media-facing delivery SHALL forward only C and D in that order.

### Requirement: End of candidate signaling

A valueless end-of-candidates SHALL close the sending peer's current generation for the identified media section, or all applicable media sections when indicated at session scope. Delivery to the external ICE service SHALL follow accompanying candidate delivery. Further additions in that scope SHALL be ignored until restart (RFC 8840 §§4.4, 8 and RFC 8838 §§13–15).

#### Scenario: Receive candidates and completion together

- **WHEN** a fragment includes new candidates and end-of-candidates for its current generation
- **THEN** the new candidates SHALL be delivered before completion
- **AND** a later addition for the closed scope SHALL be ignored.

### Requirement: Trickle INFO transaction concurrency

Each ICE agent SHALL have at most one pending Trickle ICE INFO. The sending profile SHALL aggregate candidates over unreliable transport, subject to normal non-INVITE transaction timing (RFC 8840 §10.9 and RFC 3261 §17.1.2).

#### Scenario: Accumulate candidates while awaiting an INFO response

- **WHEN** additional candidates arrive while a UDP INFO transaction is pending
- **THEN** the sender SHALL wait before opening another INFO transaction
- **AND** the next fragment SHALL aggregate the pending additions.

### Requirement: Subsequent SDP during trickling

During trickling, a later full offer or answer SHALL include previously trickled local candidates for the same generation. An updated offer SHALL increment the origin session version by one. The repeated unreliable provisional answer rule SHALL continue to apply (RFC 8840 §§3.2 and 4.2–4.3).

#### Scenario: Send an updated offer after an INFO report

- **WHEN** the endpoint sends a new full offer while trickling without changing generation
- **THEN** the offer SHALL include the candidates already conveyed by that endpoint
- **AND** its origin version SHALL increase by one.
