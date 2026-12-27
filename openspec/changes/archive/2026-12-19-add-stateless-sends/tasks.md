# Tasks

## 1. Shared flow and counted transport attempts

- [x] 1.1 Admit and hold bounded stateless operations and selectors. Verify cancellation, terminal retirement and ownership against the endpoint limits.
- [x] 1.2 Reuse UDP reservation and serialized TCP/TLS lanes for counted raw bytes. Verify pending completion, queue bounds and absence of structured hooks.

## 2. Stateless requests and responses

- [x] 2.1 Prepare request routing and Via, protect SIPS and enforce the reliable send size boundary. Verify literal UDP, failover callback control and distinct rejection or accepted failure.
- [x] 2.2 Send using immediate and host response routes and add the combined operation. Verify actual source and destination, Via order and counted fields and body.
- [x] 2.3 Locate raw URI sends and report inline or deferred results. Verify endpoint metadata, preserved raw bytes and resolution failure.

## 3. Integration

- [x] 3.1 Run format, test, race, build, vet, OpenSpec and local platform checks.
- [x] 3.2 Complete independent code and protocol reviews and resolve findings.
- [x] 3.3 Record the handoff evidence and verify readiness for local sync and archive.

## Workflow follow-up

- Sync the accepted capability, archive and verify the resulting OpenSpec state.
