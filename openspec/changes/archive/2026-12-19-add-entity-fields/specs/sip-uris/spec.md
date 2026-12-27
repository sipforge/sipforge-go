## ADDED Requirements

### Requirement: Registry names in URI header equality

URI header matching SHALL use the supported built-in alias registry before field value comparison. Known compact and canonical spellings SHALL address the same field. Unknown names SHALL continue to compare with ASCII case folding. Values SHALL retain the comparison rule for the resolved field.

#### Scenario: Compare compact and canonical URI header names

- **WHEN** otherwise equal URIs carry a supported header under its compact spelling and canonical spelling
- **THEN** the names SHALL compare as the same field under the selected equality context
