# Tasks

## 1. Client preparation and transmission

- [x] 1.1 Derive an independently owned, unsent CANCEL from the original wire INVITE. Verify exact identity, ordered routes, single Via, default hop limit and omitted fields.
- [x] 1.2 Submit CANCEL on the original flow through an independent non-INVITE client transaction. Verify provisional gating, ownership transfer, duplicate admission and method-specific responses.
- [x] 1.3 Add and verify the 64 × T1 original INVITE cancellation policy, including earlier INVITE final and independent CANCEL expiry.

## 2. Server association and responses

- [x] 2.1 Verify branch, sent-by and numeric CSeq matching alongside a separately registered CANCEL key.
- [x] 2.2 Verify matched 200, unmatched 481, pending INVITE 487 with a consistent To tag, and preservation of an existing INVITE final.
- [x] 2.3 Verify the ordinary UDP replay boundary and refusal to challenge CANCEL. Exercise the race with an application-supplied INVITE final.

## 3. Integrated verification

- [x] 3.1 Run format, test, race, build, vet, OpenSpec and local platform checks. Record actual results.
- [x] 3.2 Complete independent code and protocol reviews and resolve findings.
- [x] 3.3 Record requirement evidence and verify readiness for local synchronization and archive.

## Workflow follow-up

- Sync the accepted capability, archive and validate the resulting OpenSpec state.
