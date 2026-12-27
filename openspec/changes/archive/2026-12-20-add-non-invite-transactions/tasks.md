# Tasks

## 1. Shared transaction timer and transport support

- [x] 1.1 Normalize, update and snapshot timers. Verify defaults and independent TD updates.
- [x] 1.2 Capture counted replay bytes under the endpoint budget and join timer and transport work through retirement. Verify one-shot writer, transport holds and cleanup bounds.

## 2. Client state machine

- [x] 2.1 Verify initial send, wire identity and response-before-state order for provisional and final events.
- [x] 2.2 Verify UDP E intervals, repeat limit, F and K, reliable no-repeat behavior and suppression of matching responses after Completed.

## 3. Server state machine

- [x] 3.1 Verify initial and duplicate request delivery, explicit provisional and final sends, counted UDP replay and same-flow TCP responses.
- [x] 3.2 Verify timer J, RFC 4320 threshold and status guards, and direct send reference ownership.

## 4. Integration

- [x] 4.1 Run format, test, race, build, vet, OpenSpec and local platform checks.
- [x] 4.2 Complete independent code and protocol reviews and resolve findings.
- [x] 4.3 Record the handoff evidence and verify readiness for local sync and archive.

## Workflow follow-up

- Sync the accepted capability, archive and verify the resulting OpenSpec state.
