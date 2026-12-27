# Proposal

## Why

SipForge can answer SIP Digest challenges on the client side. Applications serving SIP requests need a composed challenge and a synchronous proof check with their own credential and authorization policy.

## What Changes

- Attach ordered origin or proxy Digest offers to prepared responses.
- Verify one selected proof using an application lookup and return a local outcome with a suggested SIP status.
- Exercise the same policy with and without TLS and the complete modern qop exchange.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-authentication` gains server challenge attachment and local proof verification.

## Impact

Covers [SIP authentication 23–31 and the server half of 13](../../../handoff/openspec/specs/sip-authentication/spec.md#L240) using the existing wire and standard proof primitives. Account storage, nonce acceptance and application authorization remain application operations.
