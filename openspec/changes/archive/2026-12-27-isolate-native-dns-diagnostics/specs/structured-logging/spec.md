## ADDED Requirements

### Requirement: Defer configured DNS diagnostics from native SIP lanes

A native SIP transaction using configured DNS SHALL keep synchronous DNS diagnostic output and trace extraction outside its transaction lane. An immediately run dependent transaction SHALL also defer output through release of its still-active outer lane. The implementation SHALL preserve inline query and send semantics and use only bounded neutral diagnostic state for delayed records.

#### Scenario: Block a cached Via maddr DNS diagnostic

- **WHEN** a server transaction responds through a Via maddr hostname and the configured DNS sink blocks while logging the cached reply
- **THEN** the transaction lane SHALL remain available for independent termination
- **AND** the diagnostic SHALL retain its safe admission correlation

#### Scenario: An accepted CANCEL triggers a cached INVITE final

- **WHEN** a CANCEL transaction synchronously starts the INVITE's 487 response and the configured DNS writer blocks
- **THEN** the outer CANCEL transaction SHALL remain available for independent termination
- **AND** the responses SHALL preserve their normal admission order and destinations
