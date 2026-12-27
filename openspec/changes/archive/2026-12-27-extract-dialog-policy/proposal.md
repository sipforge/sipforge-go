## Why

Dialog identity and route set construction can be used without creating a
live endpoint or sharing its dialog and transaction locks.

## What Changes

- Give `dialog` the comparable dialog key, branch state and owned snapshot
  operations.
- Move Call-ID and tag orientation and Record-Route projection into `dialog`.
- Use the extracted operations at the endpoint without moving branch
  publication or callback lanes in this step.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-dialogs` adds standalone Go dialog identity and route policy.

## Impact

New public dialog package. Root aliases preserve currently integrated
endpoint and higher-level clients.
