## ADDED Requirements

### Requirement: Associate initial REFER with native dialog handling

The dialog framework SHALL permit separate preparation and submission of initial REFER on an untagged client dialog with normal CSeq admission and native non-INVITE lifetimes. An accepting server SHALL be able to associate an initial REFER with a notifier dialog and confirm it with the written success response. Subscriber branches SHALL be able to establish from matching NOTIFY independently of the REFER final.

#### Scenario: Send REFER and establish a distinct report branch

- **WHEN** the application uses an untagged client dialog to submit REFER and accepts an early matching NOTIFY
- **THEN** the report SHALL establish its branch without changing the original call
