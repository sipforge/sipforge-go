## ADDED Requirements

### Requirement: Go package dependency isolation

The standalone authentication, routing, transport, transaction and dialog
packages SHALL work independently of the endpoint. The root endpoint SHALL
compose their live services without importing higher-level registration or
usage packages. Optional logging adapters SHALL remain isolated in their
own modules.

#### Scenario: An external client builds the Go endpoint

- **WHEN** a client imports the root endpoint without a logging adapter
- **THEN** its dependency graph SHALL omit the optional logger and OpenTelemetry modules
- **AND** domain packages SHALL retain the accepted import direction under the Go baseline
