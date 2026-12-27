## Why

The root package uses filename prefixes to organize substantial signaling
domains. Separate public packages make their ownership and APIs visible to Go
callers and establish explicit dependency direction.

## What Changes

- Define package boundaries for authentication, routing, registration,
  transport, transaction and dialog, with endpoint composition in the root.
- Approve the staged migration of callers, examples and tests.
- **BREAKING** Subsequent extraction changes can relocate public types and
  entry points to their owning packages.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. This change records the package design and adds no protocol behavior.

## Impact

Updates the architecture, roadmap and Go-only coverage inventory. Code and
API transitions belong to their individual extraction changes.
