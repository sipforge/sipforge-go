## ADDED Requirements

### Requirement: Carry Pion SDP through timer-driven re-INVITE

A timer-driven re-INVITE without known peer UPDATE support SHALL convey a Pion-readable full offer and accept the supported full Pion answer in the refresh success. Unchanged ordinary SDP SHALL retain its origin and media semantics. Active trickling SHALL carry the local candidates already reported for the continuing generation and advance the origin version by one.

#### Scenario: Refresh a peer without advertised UPDATE

- **WHEN** the local refresher reaches its scheduled refresh and the peer accepts offered re-INVITE
- **THEN** the offer and answer SHALL retain full media semantics
- **AND** the refresh SHALL complete through its own ACK while the session remains confirmed

#### Scenario: Refresh with candidates reported by INFO

- **WHEN** the scheduled refresh occurs after additional local candidates have been reported
- **THEN** continuing media SHALL carry the reported candidates and the next origin version
- **AND** the refresh SHALL leave already delivered remote candidate effects intact
