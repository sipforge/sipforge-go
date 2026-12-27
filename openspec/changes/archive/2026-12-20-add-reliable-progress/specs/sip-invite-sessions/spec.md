## ADDED Requirements

### Requirement: Confirm INVITE after negotiated reliable media

A reliably completed provisional offer and answer SHALL allow SDP-free INVITE success and ACK on the same dialog. The session SHALL keep the INVITE success acknowledgment lifecycle and preserve any newer accepted descriptions. Ordinary progress without a complete reliable exchange SHALL retain its original SDP placement.

#### Scenario: Confirm without repeating an early answer

- **WHEN** a negotiated provisional offer and answer completes and the server sends INVITE success
- **THEN** the client SHALL acknowledge that success independently of the PRACK transaction
- **AND** redundant SDP SHALL leave the already active pair intact
