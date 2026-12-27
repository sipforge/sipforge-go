## ADDED Requirements

### Requirement: Standalone SIP location policy

The Go routing package SHALL support numeric and platform lookup and the accepted configured DNS profile independently of an endpoint. Endpoint location SHALL preserve provider precedence, resource bounds, completion ownership and diagnostic isolation.

#### Scenario: Explicit port bypasses service discovery

- **WHEN** a caller resolves a DNS target with an explicit port and an IPv6 transport preference
- **THEN** resolution SHALL request only IPv6 addresses without service discovery and SHALL preserve the supplied port and protocol

#### Scenario: Literal bypasses resolution

- **WHEN** a caller locates a numeric SIP or SIPS destination
- **THEN** the result SHALL use the literal address without invoking either a platform or configured DNS lookup
