## ADDED Requirements

### Requirement: Live dialog branch ownership in Go

The Go endpoint SHALL use the dialog package for live branch storage,
lookup, sequence handling, usage ordering and replacement decisions.
The endpoint SHALL preserve one shared admission point for a dialog
and its associated transaction.

#### Scenario: An endpoint establishes or retires a branch

- **WHEN** endpoint traffic establishes, changes or retires a dialog branch
- **THEN** the branch state and index SHALL change atomically at the admission boundary
- **AND** sequences, usage callbacks and replacement lookup SHALL preserve their accepted behavior
