# Proposal

## Why

Applications sometimes need to obtain SIP Digest credentials after a final 401 or 407 callback has returned. The sending owner needs an explicit way to defer that challenge and resume the operation only once.

## What Changes

- Notify an opted-in handler with the authentication client, challenged request, borrowed response and opaque continuation.
- Let a declining handler fall through to ordinary synchronous Digest preparation.
- Let an accepting handler resume through the original sending owner's submission function or abandon without sending. Consume the token on the first attempt.
- Preserve the fresh transaction identity rules when resuming an actual send.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-authentication`: Add deferred Digest challenge notification and single-use continuation behavior.

## Impact

Add an optional client entry point and continuation type in the existing SIP Digest API. Existing Digest preparation and endpoint submission retain their contracts. No dependency or package changes are needed.
