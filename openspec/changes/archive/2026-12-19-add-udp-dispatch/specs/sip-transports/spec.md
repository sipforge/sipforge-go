## ADDED Requirements

### Requirement: UDP activation and publication

The endpoint SHALL bind UDP on a supported family and allocate an available port for port zero. It SHALL attach a compatible bound socket and assume lifetime responsibility on success. A rejected attachment SHALL leave ownership with its caller. The transport SHALL expose its actual bind separately from its publication and support a bounded, configurable number of receives with a default of one.

#### Scenario: Bind, attach and inspect publication

- **WHEN** a caller binds or attaches an eligible UDP socket and optionally specifies a published identity
- **THEN** the transport SHALL report the actual endpoint and the selected published identity separately
- **AND** unavailable binds and incompatible sockets SHALL reject without publishing a transport

### Requirement: Counted SIP datagrams and receive metadata

Each UDP datagram SHALL provide independent SIP input. The transport SHALL withhold incomplete and truncated packets and preserve subsequent datagrams. The receive context SHALL provide the transport, packet byte count, receive time and typed peer. An accepted complete SIP send SHALL write its encoded extent in one datagram to the explicit destination.

#### Scenario: Isolate rejected packets and deliver a complete one

- **GIVEN** a bound transport with an authorized local peer
- **WHEN** an incomplete or truncated datagram is followed by a complete request
- **THEN** only the complete request SHALL reach receive hooks with the actual peer and datagram size
- **AND** an explicit send SHALL produce one datagram containing the complete counted output

### Requirement: Graceful UDP and loop withdrawal

UDP and loop retirement SHALL withdraw new acquisitions and report shutdown. Existing retained handles and accepted operations SHALL preserve graceful use while the endpoint is live. Final release SHALL report destruction and close any owned UDP socket. Endpoint shutdown SHALL force retirement and stop admitted socket work.

#### Scenario: Retain a socket through graceful withdrawal

- **GIVEN** a live endpoint and a retained UDP transport
- **WHEN** the transport is withdrawn and the holder sends, receives and later releases
- **THEN** new acquisition SHALL be refused and the held transport SHALL continue service until release
- **AND** final destruction SHALL release the attached socket and occur after the shutdown observation
