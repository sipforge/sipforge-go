# Proposal

## Why

Some SIP paths prepare Debug snapshots before checking the configured level. Existing records also leave gaps when a timer acts or a duplicate is absorbed.

## What Changes

- Check eligibility before Debug-only preparation, including deferred work.
- Complete core diagnostics under ADR 0003, keeping one owner per decision.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `structured-logging` — require early Debug filtering and identify missing transaction and dialog decisions.

## Impact

Endpoint, DNS, routing and internal diagnostic paths retain the public API, adapter modules, privacy rules and SIP behavior of change 78. This is a Go-only requirement.
