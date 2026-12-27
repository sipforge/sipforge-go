## Why

Transaction matching and timer profiles are useful independently of
an endpoint and can move ahead of the transaction event lanes.

## What Changes

- Place the comparable wire key, client and server role, header matching
  policy and protocol timer profile in public package `transaction`.
- Use these operations in endpoint lookup, retries and admission.
- Keep transaction handles, registries, resource accounting and event
  dispatch under the existing endpoint lifecycle for this stage.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-non-invite-transactions` adds the Go wire identity and timer profile
  package. The same key and timer policy is used by existing INVITE flows.

## Impact

New public Go package. Root aliases allow existing transaction callers to
use the endpoint API during the migration.
