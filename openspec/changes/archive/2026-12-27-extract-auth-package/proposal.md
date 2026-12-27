## Why

Endpoint-independent Digest, AKA and Bearer policy and message preparation
are spread across root signaling files. A public auth package lets callers
use these operations directly with SIP messages.

## What Changes

- Move authentication engines, configuration, client state and server
  verification to `auth`.
- Expose methods for editable SIP messages and borrowed request views.
- Preserve the existing endpoint admission, prepared send identity and
  continuation wiring during this stage.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-authentication` adds standalone Go package entry points for the
  accepted authentication profiles.

## Impact

New public Go package. The root integration temporarily adapts existing
callers. Go, module dependencies and SIP protocol behavior stay as approved.
