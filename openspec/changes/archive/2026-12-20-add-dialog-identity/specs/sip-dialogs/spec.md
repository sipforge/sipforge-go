# Spec Delta

## Purpose

Define the identity, establishment, route set and retained lifetime of SIP dialog branches independently of the transactions that carry their messages.

## ADDED Requirements

### Requirement: Dialog identity and lookup

A dialog with a complete identity SHALL be indexed by case-sensitive Call-ID, local tag and remote tag. Incoming request lookup SHALL use To for the local tag and From for the remote tag. A wrong or absent identity SHALL miss.

#### Scenario: Look up a live dialog branch

- **WHEN** an incoming request and an explicit lookup supply the correct three values
- **THEN** both lookups SHALL identify the same dialog, and a change to any value SHALL prevent lookup

### Requirement: Client dialog preparation

Each new client dialog SHALL own unique Call-ID and local tag, initially absent remote tag, local party, remote party, local Contact and initial target. Omitted Contact and target SHALL inherit the local and remote URIs respectively. An invalid URI in any input position SHALL fail without creating a dialog.

#### Scenario: Prepare two independent client dialogs

- **WHEN** a caller supplies explicit Contact and target for one dialog and uses defaults for another
- **THEN** both SHALL own their inputs, unique identity and an absent remote tag, and each SHALL expose its respective Contact and target

### Requirement: Initial client route set and Trying

A client dialog SHALL accept an independently owned, ordered route set before the first INVITE submission. A prepared INVITE SHALL carry that route order and initial target. A matching 100 response SHALL leave the initial target, routes and remote tag unchanged.

#### Scenario: Keep preloaded routes through initial 100

- **WHEN** an INVITE prepared with initial routes A and B receives an untagged 100
- **THEN** its dialog SHALL retain the initial target, route order A then B and absent remote tag

### Requirement: Early and confirmed INVITE branches

A tagged 101–199 with Contact and matching Call-ID, From tag and INVITE CSeq SHALL establish an early branch using To, Contact and reversed Record-Route. The first matching 2xx SHALL confirm the branch, adopt Contact and replace the entire route set, including an empty set. Confirmation SHALL preserve accumulated sequences. Repeated 2xx SHALL leave established state unchanged.

#### Scenario: Replace an early route set on confirmation

- **WHEN** a previously early branch receives its first 2xx with a new Contact and no Record-Route
- **THEN** it SHALL become confirmed with the new target, an empty route set and its prior sequences

#### Scenario: Establish on first successful final

- **WHEN** the first establishing response is a matching 2xx
- **THEN** the confirmed branch SHALL become searchable under its three values and contain the response's target and reversed routes

#### Scenario: Ignore a final with a conflicting dialog identity

- **WHEN** a response reaches the original INVITE transaction key with another Call-ID, From tag or CSeq and a later valid 2xx arrives
- **THEN** the conflicting response SHALL leave the INVITE state and deadlines intact and the valid response SHALL still establish the branch

### Requirement: Forked client INVITE branch identity

A valid later 2xx to the initial INVITE with a new remote tag SHALL be available to the configured fork handler. A dialog created for that response SHALL share the Call-ID and local tag of the original INVITE, and own its remote tag, Contact and reversed route set independently.

#### Scenario: Establish a second successful branch

- **WHEN** a fork handler creates a branch for a distinct To tag
- **THEN** both tagged branches SHALL be independently searchable with their own targets and route sets

### Requirement: Server dialog establishment and association

Server creation for a matching untagged initial INVITE SHALL retain its Call-ID, From tag, To and From parties, Contact target, remote CSeq and Record-Route values in wire order. It SHALL assign a local tag, retain the supplied local Contact or default to the To URI and associate the dialog with the request and its server transaction. Creation SHALL return an owned temporary hold.

#### Scenario: Associate the initial receive and transaction

- **WHEN** a user creates a dialog for a valid initial INVITE
- **THEN** the receive context and transaction SHALL expose the same dialog with the incoming identity and the generated local tag

### Requirement: Server dialog response routing fields

An initial establishing INVITE response SHALL use the server dialog's local To tag and Contact and preserve original Record-Route values and parameters in wire order. A tagged provisional SHALL publish an early state, and the first accepted 2xx SHALL publish a confirmed state. Preparing or rejecting a response SHALL leave the state unchanged.

#### Scenario: Confirm with original Record-Route values

- **WHEN** an initial server INVITE with Record-Route values A and B receives an accepted 200
- **THEN** the wire response SHALL include A then B with original parameters, the local Contact and the dialog's local tag

#### Scenario: Reject changed parties before emitting an establishing response

- **WHEN** a prepared response changes the original From or To URI before submission
- **THEN** validation SHALL reject the changed identity with no wire output or dialog state change

### Requirement: Dialog holds and transaction lifetime

Successful retained lookup SHALL acquire ownership under registry protection. The scoped lookup operation SHALL lend access only for the callback. A pending associated transaction SHALL keep the dialog live through cleanup. A dialog SHALL leave lookup after its final owning hold is released or the endpoint closes.

#### Scenario: Keep a dialog searchable during transaction cleanup

- **WHEN** all application handles are released while an associated transaction is pending
- **THEN** the dialog SHALL remain discoverable until that transaction finishes cleanup and all retained lookup holds are released
