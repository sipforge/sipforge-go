## ADDED Requirements

### Requirement: Timer occurrence resource ownership

Each admitted associated timer occurrence SHALL own one reference. Rejected scheduling SHALL preserve pending ownership. A successful cancellation SHALL release the removed occurrence's hold before returning, including any finalization. A claimed occurrence SHALL keep its hold until its callback returns.

#### Scenario: Reject replacing an association and cancel before claim (handoff runtime-lifecycle 16–18)

- **WHEN** a caller schedules an associated occurrence, attempts a duplicate with a different resource and cancels while the occurrence remains unclaimed
- **THEN** only the original resource SHALL have been retained
- **AND** cancellation SHALL release it, complete any finalization and suppress callback delivery

#### Scenario: Claim and rearm with different resources (handoff runtime-lifecycle 19–21, 23)

- **WHEN** cancellation is attempted while the occurrence's callback is paused and that callback later schedules a new associated occurrence
- **THEN** cancellation SHALL report no pending removal while no new occurrence exists
- **AND** the original hold SHALL remain until the callback returns
- **AND** each occurrence SHALL release its own hold once, with the original released before the new callback can begin

### Requirement: Timer synchronization lifetime

A scheduler SHALL release its internal scheduling resources on shutdown. Shutdown SHALL preserve unrelated caller-owned resources.

#### Scenario: Close an idle timer scheduler (handoff runtime-lifecycle 22)

- **WHEN** the owner closes an idle scheduler after its work has drained
- **THEN** all scheduler workers SHALL exit and an independent caller-owned resource SHALL remain usable
