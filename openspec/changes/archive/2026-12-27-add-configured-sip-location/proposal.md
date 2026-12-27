## Why

SIP location needs to use the configured DNS client for selected deployments, integrate SRV results with existing endpoint routing and preserve endpoint completion ownership.

## What Changes

- Allow an endpoint to use an explicitly supplied configured DNS resolver for named targets.
- Query addresses directly for an explicit port and select one transport-specific SRV service otherwise.
- Apply SIP-specific fallback and preserve ordered secure candidates, trace correlation and exactly-once completion.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-routing` adds configured DNS location and its completion and fallback profile.

## Impact

Covers SIP routing handoff 17–23 and 25–26. Reuses the existing location owner, standalone DNS resolver and default platform behavior. Adds no network or logging dependency.
