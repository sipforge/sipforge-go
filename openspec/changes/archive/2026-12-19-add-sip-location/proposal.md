# Proposal

## Why

SIP route preparation returns a host and transport preference. A stateless sender needs independently owned socket candidates from that route and an endpoint-local way to substitute an application resolver.

## What Changes

- Locate numeric targets directly with transport-specific default ports and effective address families.
- Resolve hostnames through the platform address lookup with the caller's context.
- Allow an endpoint to install and reset a provider that receives every admitted target and can complete synchronously or asynchronously.
- Bound candidates and pending operations. Preserve provider order, metadata and error status. Stop pending location work during endpoint closure.
- Keep configured SIP SRV discovery for change 77.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-routing` gains direct and platform location, inline and deferred completion, provider replacement and cancellation.

## Impact

Adds a location candidate, provider function, endpoint location methods and location limits. Reuses `RouteTarget`, transport metadata, the existing Go host lookup and context cancellation. The roadmap maps this work to SIP routing requirements 15, 16, 24, 27 and 28 and the inline part of requirement 25.
