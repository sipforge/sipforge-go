# Tasks

## 1. Transaction identity and registry

- [x] 1.1 Derive owned client, server and merged keys from typed SIP fields. Verify branch, method, sent-by and tag handling.
- [x] 1.2 Add bounded endpoint-owned registration and atomic retained or scoped lookup. Verify fresh state, duplicate rejection, resource limits and a retained Destroyed snapshot.

## 2. Receive stage and lifecycle

- [x] 2.1 Install the optional receive stage. Verify matched messages and owner-only synchronous server initialization before later modules, and unmatched request and response disposition.
- [x] 2.2 Verify immediate and scheduled local termination, final reference release, shutdown and cancellation races with the existing timer scheduler.

## 3. Integration

- [x] 3.1 Run format, test, race, build, vet, OpenSpec and local platform checks.
- [x] 3.2 Complete independent code and protocol reviews and resolve findings.
- [x] 3.3 Record the handoff evidence and verify readiness for local sync and archive.

## Workflow follow-up

- Sync the accepted capability, archive and verify the resulting OpenSpec state.
