## ADDED Requirements

### Requirement: Register and prepare presence SIP subscriptions

The package SHALL register the canonical presence event with PIDF followed by XPIDF. Creation SHALL leave a new subscriber in NULL without committed presence and allow omission of the generic Event ID. Prepared SUBSCRIBE SHALL be bodyless, preserve the usage identity and headers, and use the explicit expiry or stored duration. The duration defaults to 3600 seconds, with a 600-second compatibility choice. The selected default SHALL also cap notifier grants.

#### Scenario: Prepare initial and removal requests

- **WHEN** a caller prepares a presence SUBSCRIBE with the Event ID omitted and later prepares explicit expiry zero
- **THEN** the requests SHALL advertise PIDF followed by XPIDF and include the usage's configured headers
- **AND** preparation SHALL leave the requests unsent

### Requirement: Admit presence notifiers with applicable media

Notifier creation SHALL preserve the accepted Event spelling and identifier. It SHALL report missing or invalid Event as 400 and a different event as 489. For unavailable representation on a positive SUBSCRIBE it SHALL report 406. The caller SHALL own the initial response and presence disclosure. A SUBSCRIBE body SHALL carry no implicit presence filter.

#### Scenario: Accept mixed-case Event and select a representation

- **WHEN** initial presence requests omit Accept, offer application/* or offer only XPIDF
- **THEN** their media choices SHALL be PIDF, PIDF and XPIDF respectively
- **AND** acceptance SHALL remain separate from the first notification

### Requirement: Match and replace the accepted presence media choice

An explicit Accept SHALL select the highest positive quality after applying range specificity. PIDF SHALL match applicable wildcards, while XPIDF SHALL require a concrete range. Equal explicit weights SHALL use offer order. The latest accepted refresh SHALL set the format for its confirmation and following state notifications. A rejected positive refresh SHALL preserve the current format. Accepted expiry zero with no representation SHALL use a bodyless terminal notification.

#### Scenario: Apply a weighted or revised offer

- **WHEN** an active PIDF usage accepts a refresh with only XPIDF and later refuses a positive refresh with no presence format
- **THEN** its confirmation and subsequent bodies SHALL use XPIDF
- **AND** the refused refresh SHALL receive 406 and SHALL produce no confirmation

### Requirement: Prepare notifier status independently of sending

The notifier SHALL copy application status and preserve each established tuple ID while its position remains populated. Clearing status SHALL leave SIP state and transmission unchanged. A prepared state-bearing NOTIFY SHALL use the local dialog identity and selected format. An explicit nonterminal preparation SHALL require tuples. Current and terminal preparation SHALL support an empty body.

#### Scenario: Update an established position and prepare a NOTIFY

- **WHEN** a caller supplies a new contact and different ID at a populated position
- **THEN** the unsent PIDF draft SHALL preserve that position's established ID and use the new contact

### Requirement: Apply presence renewal and notification defaults

The subscriber SHALL renew with the stored duration when its renewal callback is absent. The notifier SHALL confirm a positive accepted refresh with current state. Removal and server expiry SHALL cause a terminal NOTIFY with reason timeout under the default policy. An installed callback SHALL own its corresponding submission.

#### Scenario: Confirm an accepted refresh or release callback ownership

- **WHEN** one notifier has no refresh callback and a second has an application refresh callback
- **THEN** the first SHALL send the ordered confirmation and the second SHALL let its callback provide the required notification

### Requirement: Select and validate complete presence notification content

The subscriber SHALL accept PIDF and XPIDF by case-insensitive media type and subtype. In multipart it SHALL choose the first immediate PIDF part or the first immediate XPIDF part if there is no PIDF. An unsupported or unparseable selection SHALL preserve committed status. The default response SHALL be 488 with Accept and Warning. An explicit successful policy SHALL permit application handling without a replacement candidate.

#### Scenario: Select a malformed preferred multipart part

- **WHEN** XPIDF accompanies a malformed preferred PIDF in a multipart NOTIFY
- **THEN** the PIDF parse failure SHALL cause the configured bad-content outcome and SHALL preserve the committed document

### Requirement: Publish accepted presence snapshots in notification order

The subscriber SHALL expose a parsed candidate during the receive callback with the prior SIP state. A successful response SHALL commit the complete candidate before publishing resulting state. A rejection SHALL preserve committed presence. A successful empty PIDF SHALL clear previous tuples. A bodyless NOTIFY SHALL retain the full document and expose prior typed values without tuple handles. Owned copies SHALL survive callback return and teardown.

#### Scenario: Reject and replace complete presence state

- **WHEN** a callback rejects a candidate with new tuples and later accepts a document containing zero tuples
- **THEN** the first result SHALL preserve the old document and the second SHALL clear the typed status before its state callback

#### Scenario: Accept bodyless termination

- **WHEN** a usage accepts a bodyless terminal NOTIFY
- **THEN** it SHALL keep the previous full presence and expose its scalar entries without PIDF tuple handles
