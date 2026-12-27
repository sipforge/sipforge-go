## Purpose

Carry application-supplied UDP publication and observable SIP address information independently of socket and Contact policy.

## ADDED Requirements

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
