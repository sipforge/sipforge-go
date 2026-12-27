## ADDED Requirements

### Requirement: Complete an incoming dialog target refresh

Adopt the valid Contact from an accepted incoming target-refresh request when sending a reliable provisional response, a successful final or an in-dialog request to the proposed target. An error before completion SHALL preserve the previous target. A later error SHALL preserve a completed refresh. The dialog's ordered routes SHALL remain intact.

#### Scenario: Accept or refuse a proposed UPDATE target

- **WHEN** an in-dialog UPDATE proposes a new Contact
- **THEN** success SHALL adopt that Contact and a rejection before completion SHALL retain the previous target

#### Scenario: Preserve a Contact accepted in reliable progress

- **WHEN** a re-INVITE proposes a new Contact and its reliable provisional completes the refresh
- **THEN** a later non-success final SHALL keep the new Contact target and original routes

### Requirement: Receive dialog target refresh evidence

On receiving an eligible reliable provisional or a successful response to a target refresh, adopt its valid Contact when present. An ordinary provisional SHALL leave an existing target unchanged. An in-dialog request received on the proposed local target can complete an earlier outgoing refresh. Only the matching initial INVITE success can establish the confirmed route set for an early dialog.

#### Scenario: Receive reliable progress and a later error

- **WHEN** a valid negotiated reliable provisional carries a new Contact
- **THEN** PRACK and later eligible requests SHALL follow the refreshed target
- **AND** an ordinary provisional or later error SHALL keep that accepted target intact

#### Scenario: Preserve early routes during UPDATE

- **WHEN** an early UPDATE success returns a new Contact and a different Record-Route
- **THEN** subsequent early routing SHALL use the new Contact and the old route set
- **AND** initial INVITE confirmation SHALL use the route set from its own success

#### Scenario: Confirm after a peer already changed its early target

- **WHEN** an early peer completes an in-dialog target refresh and then returns a different Contact in the initial INVITE success
- **THEN** confirmation SHALL retain the early refresh target and use the route set from the INVITE success
