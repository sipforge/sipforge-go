# Proposal

## Why

The approved mobile SIP profile needs operational AKAv1-MD5 and AKAv2-MD5 preparation with a built-in MILENAGE backend and application-controlled credential access.

## What Changes

- Expose AKA algorithm metadata and an explicitly constructed mobile AKA preparer.
- Authenticate the network token with the approved MILENAGE backend, apply the mobile caller's sequence policy and prepare the selected no-qop Digest response.
- Supply a typed response callback for application-backed credentials and propagate callback failures without preparing a renewed request.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-authentication`: Add the approved optional mobile AKA profile, including built-in and application-supplied response operations.

## Impact

Use the Go standard library with no module dependency. This change covers [SIP authentication 38–40](../../../../handoff/openspec/specs/sip-authentication/spec.md#L387). Ordinary Digest and server-side algorithm selection retain their existing policy.
