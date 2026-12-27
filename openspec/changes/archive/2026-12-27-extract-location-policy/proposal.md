## Why

Endpoint location admission and SIP resolver policy currently share the root
package. Extracting the policy gives callers endpoint-independent location
while keeping cancellation, diagnostics and resource limits with the
sending owner.

## What Changes

- Move literal, platform and configured DNS policy to `routing`.
- Expose the candidate type, platform lookup and configured DNS lookup for
  callers that own their work and context.
- Preserve endpoint provider precedence, admission, completion and logging.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-routing` adds standalone location entry points for the accepted
  platform and configured resolver profiles.

## Impact

Public routing package gains lookup functions and candidate types. Existing
endpoint methods adopt the same policy with the current lifetime and logging
adapters.
