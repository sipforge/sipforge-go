## Why

Initial INVITEs, forks and event usages share live dialog state. The dialog
package needs to maintain that state and its indexes for endpoint traffic.

## What Changes

- Give the dialog package the live branches, index, retirement and storage
  accounting, sequence policy and usage dispatch.
- Move Replaces parsing and branch eligibility to the dialog package.
- Keep shared endpoint admission for dialog and transaction attachment,
  transport submission, reference tracking and diagnostic delivery.

## Capabilities

### Modified Capabilities

- `sip-dialogs`: Live Go dialog ownership and atomic composition with transactions.

## Impact

Endpoint callers keep the existing lifecycle and callback rules.
The change preserves dialog and transaction wire behavior.
