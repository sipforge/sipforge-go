## ADDED Requirements

### Requirement: Omit default Contact from an ordinary dialog MESSAGE

An ordinary MESSAGE prepared on a dialog SHALL omit the default dialog Contact. It SHALL preserve the current target, routes, dialog identity and local sequence contract.

#### Scenario: Prepare a MESSAGE with a saved dialog Contact

- **WHEN** a caller prepares MESSAGE on a confirmed dialog that has a stored local Contact
- **THEN** the prepared request SHALL have no Contact
- **AND** the stored local Contact SHALL remain available to the dialog
