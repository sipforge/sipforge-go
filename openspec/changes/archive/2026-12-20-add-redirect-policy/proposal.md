# Proposal

## Why

Applications need to control whether an outgoing initial INVITE follows the contacts in a temporary redirect. Redirect processing must preserve one session and its identity while giving each delivery attempt its own transaction.

## What Changes

- Offer unique eligible Contact targets in stable preference order to an application policy.
- Support following with original or replaced called identity, skipping, stopping and deferring.
- Isolate each fresh INVITE transaction and continue after ordinary failures until success, global failure or exhaustion.
- Keep the existing transaction owner responsible for unsuccessful final ACK.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-invite-sessions` adds initial INVITE redirection from requirements 23–27 in `handoff/openspec/specs/sip-invite-sessions/spec.md`.

## Impact

The `invite` package adds opt-in redirect decisions and resumption. The root dialog owner prepares a fresh initial delivery for the selected target. The change retains the Go baseline and existing dependencies.
