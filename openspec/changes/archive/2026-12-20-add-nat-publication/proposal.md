# Proposal

## Why

Applications can supply a UDP publication discovered by their own network policy. SIP traffic needs an independent bind address, Via sent-by, registered Contact and observable response routing information.

## What Changes

- Verify published UDP identity through socket attachment, retained restart and real REGISTER traffic.
- Expose the registrar's received address and numbered rport on REGISTER results.
- Verify symmetric UDP responses use the real source and receiving socket independently of publication.

## Capabilities

### New Capabilities

- `sip-nat-integration` defines application-supplied UDP publication, registration observations and symmetric response behavior.

### Modified Capabilities

## Impact

This change covers requirements 1–5 of `handoff/openspec/specs/sip-nat-integration/spec.md`. It reuses the established UDP and registration APIs and expands `RegistrationResult` with typed observation values. Applications provide external mappings. ICE, STUN, TURN and flow maintenance belong outside this change.
