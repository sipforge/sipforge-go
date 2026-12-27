## ADDED Requirements

### Requirement: TLS listener and outbound acquisition

An endpoint SHALL register a TLS listener and outgoing factory with separate actual and published endpoints. TLS acquisition SHALL return an owned handle that can be pending. Ordinary reuse SHALL match TLS type, observed peer endpoint and compatible immutable client security policy, including server name. Missing compatible factory and eligible connection SHALL fail acquisition.

#### Scenario: Acquire for a locally trusted peer

- **GIVEN** a registered TLS listener and a configured authenticated client policy
- **WHEN** acquisition targets the listener's assigned address and port
- **THEN** the caller SHALL obtain an independently retained transport
- **AND** an eligible same-peer and same-policy acquisition SHALL reuse it
- **AND** a different client identity or verification policy SHALL require an independent connection

### Requirement: TLS local negotiation diagnostics

TLS SHALL expose local attempt and negotiated state separately from SIP transport lifetime. The configured outgoing trust chain and reference identity checks and application veto SHALL apply before local publication. An outgoing verification failure SHALL expose a typed terminal diagnostic and SHALL NOT emit Connected.

#### Scenario: Reject trust or identity failure

- **WHEN** an outgoing connection presents an untrusted or mismatched server identity
- **THEN** local negotiation SHALL fail and publish the classification of that failure
- **AND** no locally rejected transport SHALL transmit SIP

#### Scenario: Report missing required client certificate

- **WHEN** the TLS listener requires an authenticated client certificate and the peer supplies none
- **THEN** failed acceptance SHALL expose the local and peer addresses and a cause
- **AND** the listener SHALL emit neither Connected nor SIP ingress for that socket

### Requirement: SIP framing over authenticated TLS

An established TLS stream SHALL deliver SIP plaintext with complete counted Content-Length framing and independent receive metadata. It SHALL preserve owned frames and withhold a partial message when input ends. Leading CRLF pairs SHALL be skipped and consecutive frames SHALL be delivered once in order.

#### Scenario: Receive a complete frame and a partial suffix

- **WHEN** a locally authenticated TLS stream contains a complete SIP frame followed by a partial frame
- **THEN** the endpoint SHALL deliver the complete frame with its actual source endpoint and exact counted length
- **AND** the partial suffix SHALL remain private until complete or be discarded at terminal EOF

### Requirement: TLS send timing and shutdown

An accepted pending TLS send SHALL settle once after local success or failure. An established idle TLS stream SHALL support a counted inline result without a completion callback. Queued frames SHALL remain local until verification permits delivery. Forced close SHALL report disconnection before returning and final destruction SHALL follow final reference release.

#### Scenario: Send before and after authentication

- **WHEN** SIP is queued during negotiation
- **THEN** a verified successful stream SHALL write the message once and deliver its counted result
- **AND** failure SHALL complete the queued send once with its error and no SIP bytes sent
- **AND** a later write admitted inline on an idle established stream SHALL return its result without invoking its completion

#### Scenario: Force shutdown while held

- **WHEN** a caller forces an established TLS transport to shut down while retaining a reference
- **THEN** disconnection SHALL be reported synchronously
- **AND** the retained transport SHALL remain valid for state inspection until final release
