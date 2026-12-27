# Tasks

## 1. Dialog sends and ACK

- [x] 1.1 Verify prepared identity, target and routes with automatic or explicit CSeq and unchanged preparation state.
- [x] 1.2 Verify ordinary INVITE and OPTIONS wire CSeq, accepted sequence advancement, associated send and transaction, callback closure and retention on rejection.
- [x] 1.3 Verify per-branch success ACK routes, actual transmitted INVITE credentials, new Via, unchanged CSeq and absence of an ACK client transaction.

## 2. Usage dispatch and incoming sequence

- [x] 2.1 Verify ordered receive usages, handled short-circuit and independent transaction notifications with the initial server association.
- [x] 2.2 Verify first remote CSeq, higher gaps, duplicate replay, lower rejection, ACK exemption and no confirmed route or non-refresh target change.

## 3. Preferences and bound transport

- [x] 3.1 Verify copied remote capabilities, presence, ASCII membership, replacement, removal, strict update and initial server Support.
- [x] 3.2 Verify the bound UDP packet source, retained Contact, owner lifetime and transport-scoped Via override before and after a switch or clear.

## 4. Integrated verification

- [x] 4.1 Run format, test, race, build, vet, OpenSpec and local platform checks. Record actual results.
- [x] 4.2 Complete independent code and protocol reviews and resolve findings.
- [x] 4.3 Record requirement evidence and verify readiness for local synchronization and archive.

## Workflow follow-up

- Sync the accepted capability, archive and validate the resulting OpenSpec state.
