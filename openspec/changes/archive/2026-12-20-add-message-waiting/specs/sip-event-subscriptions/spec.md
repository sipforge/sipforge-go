## ADDED Requirements

### Requirement: Delegate opted-in unsolicited NOTIFY to the endpoint

A registered package SHALL be able to let an unsolicited out-of-dialog NOTIFY continue to endpoint modules. This SHALL create no package usage, invoke no subscription callback and send no package response. Existing in-dialog association and refusal rules SHALL remain in effect.

#### Scenario: Receive message-summary outside a dialog

- **WHEN** an opted-in event receives an unsolicited NOTIFY with no To tag and no associated transaction
- **THEN** endpoint handlers SHALL have the opportunity to handle the request

### Requirement: Allow application media in prepared notifier drafts

An application-owned draft MAY carry content before its media is admitted. Submission and final wire validation SHALL enforce the applicable accepted SUBSCRIBE offer even if the draft body was edited. Packages selecting a required representation for admission SHALL be able to admit other explicitly offered application media on submission.

#### Scenario: Prepare then attempt to send an unsupported type

- **WHEN** the application prepares a text/plain body for a subscriber that accepted only application/simple-message-summary
- **THEN** the draft SHALL expose the text/plain body and submission SHALL reject it without sending

#### Scenario: Confirm removal without inherited incompatible content

- **WHEN** an accepted zero-expiry request excludes the remembered body media and an automatic or application-owned terminal NOTIFY would otherwise inherit it
- **THEN** its terminal confirmation SHALL be bodyless

#### Scenario: Confirm removal with an eligible alternative

- **WHEN** an accepted zero-expiry request offers the application's alternate type and omits the package's usual representation
- **THEN** an eligible alternate body SHALL remain available for the terminal confirmation
