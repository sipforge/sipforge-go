## Why

Final cross-capability review found that a SIP server transaction can call a caller-owned DNS diagnostic backend during a cached Via hostname lookup while its transaction lane is still active.

## What Changes

- Defer synchronous configured DNS diagnostics and SIP fallback diagnostics until the initiating native lane releases.
- Preserve neutral trace correlation, all inline DNS outcomes and existing transport and transaction timing.
- Add a local blocked-writer regression on a server transaction responding to an explicit Via maddr hostname.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `structured-logging` states the existing native-lane diagnostic isolation rule for configured DNS dependencies.

## Impact

A correctness follow-up to 19, 77 and 78 under ADR 0003. No public API or discovery policy changes.
