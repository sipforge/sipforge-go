# Proposal

## Why

The approved named-parameter Bearer profile needs to prepare initial REGISTER credentials while Digest continues to handle its own challenges. The optional AKA backend requires a separate approval and can be evaluated independently.

## What Changes

- Construct and parse the named Bearer Authorization and Proxy-Authorization fields.
- Prepare origin Authorization for an initial REGISTER only when the application opts in to the named profile.
- Return a distinct unsupported-scheme result when Digest renewal receives only an applicable Bearer challenge.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-authentication`: Add named-parameter Bearer credential representation, initial REGISTER preparation and Digest renewal separation.

## Impact

Add a typed Bearer field to the existing SIP codec and an optional preparer to the root package. The change covers [SIP authentication 35–37](../../../handoff/openspec/specs/sip-authentication/spec.md#L360). Requirements 38–40 retain the separate AKA approval gate. No dependency or toolchain change is required.
