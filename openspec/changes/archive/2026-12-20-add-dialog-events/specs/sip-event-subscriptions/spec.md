## ADDED Requirements

### Requirement: Terminate a subscriber usage locally

Explicit subscriber termination SHALL end live branches without sending a SIP request, cancel pending work and leave terminal state available for inspection. It SHALL report state only when requested. An already claimed callback MAY finish, and requested terminal state callbacks SHALL follow the native serialized state delivery.

#### Scenario: Explicitly end multiple branches

- **WHEN** an application locally terminates a subscriber with two live branches and requests state reporting
- **THEN** each branch SHALL report TERMINATED once and no SIP request SHALL be sent

#### Scenario: End a usage silently

- **WHEN** an application requests local termination without reporting
- **THEN** the subscriber SHALL expose its terminal state and no local termination callback SHALL run
