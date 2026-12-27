## Context

At the start of the refactor, the root package contains 97 implementation
files and 109 test files. The endpoint lock protects registrations of
transports, transactions and dialogs. The transaction record directly owns
dialog attachment and native state. Authentication state can use SIP data
independently, while prepared request renewal also needs ownership checks,
strict-route restoration and resubmission.

## Decisions

Adopt [ADR 0004](../../../../docs/adr/0004-domain-packages.md). Start with auth
and the existing separation between typed SIP fields, credential policy and
request admission. Allow domain packages to consume endpoint-owned services
through narrowly scoped operations until those services are extracted. Keep
the transaction-to-dialog attachment atomic through the transport and
transaction stages. Interpret the roadmap's package dependencies as final
ownership, with interim wiring documented in its owning extraction.

## Risks and verification

Check normal and race paths across each migrated boundary. Pay particular
attention to inline callbacks, repeated events, strict-route restoration,
locks and diagnostic writers. Repeated state and compatibility layers are
costs to eliminate as consumers migrate.
