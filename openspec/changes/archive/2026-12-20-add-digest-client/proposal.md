# Proposal

## Why

Stateful SIP callers can send requests and receive final responses. They need to prepare Digest authorization for an ordinary challenge using an explicit credential and algorithm policy.

## What Changes

- Parse, construct, copy and write ordered typed Digest fields.
- Add client credential selection and the standardized SIP Digest client proof for supported algorithms.
- Prepare an owned reference for a subsequent send while preserving request identity and restoring strict routing.
- Provide explicit legacy and initial authorization preferences.

## Capabilities

### New Capabilities

- `sip-authentication` defines typed authentication fields, Digest algorithm policy and client preparation.

### Modified Capabilities

None.

## Impact

Adds a standalone SIP field API and an endpoint-side client session. Uses Go's standard hash and randomness implementations. Covers [SIP authentication 1–18 and 20–22](../../../handoff/openspec/specs/sip-authentication/spec.md#L9). Server verification, deferred continuations and REGISTER resend sequencing belong to subsequent changes.
