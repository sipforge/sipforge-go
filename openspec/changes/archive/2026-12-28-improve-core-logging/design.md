# Design

## Context

ADR 0003 and change 78 define opt-in, endpoint-local structured diagnostics. Go evaluates arguments before a method call. Filtering in the sink alone leaves unnecessary work in protocol paths.

## Goals / Non-Goals

**Goals**

- Gate Debug work at its owner and complete lifecycle, transport, routing, transaction and dialog diagnostics.
- Keep trace snapshots and existing bounds for work that crosses ownership boundaries.

**Non-Goals**

- No public API, adapter, dependency or SIP behavior changes. No application-service expansion.

## Decisions

- Use Enabled before direct field construction. Under a shared lock, transaction lane or readiness gate use Permits, retain only bounded neutral data and check Enabled outside ownership before building fields. Calling the backend during admission could block progress.
- Classify mixed-severity outcomes only as far as necessary to preserve Warn and Error. Preserve trace capture for possible higher-severity results.
- Extend existing records where an action already has an owner. Distinguish timer-driven actions, duplicate suppression and deferred replay. Keep final outcomes and higher-severity events ahead of background details.
- Use only stable operations, bounded categories, counts, state and internal generations. Never retain protocol buffers or application errors for logging.

## Risks / Trade-offs

A custom sink may reject Debug even when the configured threshold permits it. Deferred paths can then retain a minimal snapshot until release. Existing synchronous output and bounded batch limits remain in effect.

A subscriber can create a dialog under its own lock using a cloned NOTIFY.
The clone has no scoped transaction. Recover the owner from the existing
transaction registry and defer the record to lane release. If the owner
cannot be resolved for a clone, omit this diagnostic to avoid a synchronous
backend call under the subscriber lock. The transaction key stays internal.
