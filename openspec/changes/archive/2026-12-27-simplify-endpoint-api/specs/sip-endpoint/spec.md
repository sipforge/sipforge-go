## ADDED Requirements

### Requirement: Domain operations compose through the Go endpoint

Go applications SHALL construct authentication and registration clients in
their owning packages. Standalone routing and transport lookups SHALL use
their owning packages. The endpoint SHALL compose prepared message ownership,
reference lifetime, dispatch and forwarding.

#### Scenario: An application uses domain values with an endpoint

- **WHEN** an application prepares requests or responses with the endpoint
- **THEN** it SHALL be able to use domain wire keys, transport options and client instances directly
- **AND** route selection, request and response forwarding, and reference ownership SHALL preserve their accepted behavior
