## Why

Publication, subscription and registration still accept endpoint-local
authentication types. These consumers can use the public auth package
directly now that it owns client state and credential policy.

## What Changes

- **BREAKING** Use `*auth.DigestClient` in registration and event options
  and callbacks, and use `auth.DigestClientOptions` for publication.
- Expose endpoint-owned preparation and challenge handling on `SendContext`
  with clients supplied from `auth`.
- Deprecate the previous direct endpoint Digest client entry points for the
  remainder of the package refactor.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. The change migrates Go types and call sites with the already
accepted SIP behavior.

## Impact

Registration, publication, subscription and deferred authentication callers
move to the public auth client. SIP codec, module dependencies and protocol
rules stay as approved.
