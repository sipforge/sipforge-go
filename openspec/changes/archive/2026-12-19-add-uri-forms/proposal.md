## Why

SIP messages can carry telephone and other URI schemes alongside SIP/SIPS values. A standalone address parser also needs to retain display names and bracketed child URI scope.

## What Changes

- Add TEL parsing, counted writing, comparison and RFC 3966 standard-use validation.
- Preserve ordinary fallback URI spelling and implement standalone name-address scope, display and deep ownership.
- Integrate the common standalone URI contract while preserving the dedicated SIP/SIPS API.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-uris` gains telephone, opaque and name-address values and their standalone utility operations.

## Impact

The `sip` codec owns all URI forms. SIP header continuation and enclosing header parameters belong to the typed header change.
