## Why

Initial SIP message and routing changes need structured SIP and SIPS URIs with consistent ownership, escaping and field-specific syntax. A standalone codec also needs exact range parsing and bounded output.

## What Changes

- Parse ordinary SIP and SIPS address components from counted input, preserving ordered parameters and URI headers.
- Define context-specific rendering, equality, independent ownership and protocol validation.
- Introduce the standalone URI contract after the maintainer's API decision.

## Capabilities

### New Capabilities

- `sip-uris` defines SIP and SIPS syntax, values, context-dependent rendering and matching.

### Modified Capabilities

## Impact

The `sip` package gains URI behavior used by later URI forms, message parsing, typed fields and routing. No dependency changes.
