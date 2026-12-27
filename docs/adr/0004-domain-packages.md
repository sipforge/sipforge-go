# ADR 0004 — Public signaling packages

**Status** Accepted by the maintainer. The extraction sequence is tracked in
the [roadmap](../roadmap.md#domain-package-refactoring). [ADR 0005](0005-endpoint-services.md) extends the
decision to the endpoint package and its runtime services.

## Context

The endpoint package holds 97 implementation files and 109 test files at the
start of the refactor. Transport, transaction, dialog, routing, registration
and authentication are recognizable by filename prefixes. Their ownership and
dependencies are harder to see. Endpoint methods are spread over 46 files.
The previous package layout intentionally put several state machines under one
endpoint lock. For example, initial notifier admission validates transaction
state, publishes a dialog and attaches it to the receive context in one
critical section.

## Decision

Give authentication, routing, registration, transport, transaction and dialog
their own public Go packages. Each package owns its concrete types and the
behavior that maintains their invariants. Keep endpoint construction,
configuration, module dispatch, service composition and endpoint shutdown in
`sipforge`. Make standalone operations usable through their domain package
with SIP data and explicit inputs.

Update repository clients, tests and examples to the new APIs as a package is
extracted. Import paths and signatures may change. Carry any temporary
migration adapters only while callers still need the old entry point. Record
migration instructions for each affected group of callers. Export operations
that have a concrete public use. Keep the cross-package wiring of lifetime,
queue and timer services private where possible.

Keep dependency direction acyclic. Routing and authentication consume SIP
data. Transactions use transport metadata and receive route and transport I/O
through endpoint composition. Dialog and registration own their state and
consume transaction services. Endpoint setup supplies
capabilities to the packages it composes. Narrow callbacks can deliver
results to an owner via its existing serialization point. Cross-domain
operations that currently commit under the endpoint lock keep a single
commit point until the new owner has an equivalent admission and publication
operation.

## Consequences

The migration changes public Go call sites. It preserves accepted wire
behavior, buffer ownership, timer and callback order, cancellation,
shutdown, resource limits and the diagnostic policy in
[ADR 0003](0003-structured-logging.md). In particular, keep logging backends
and trace extraction off endpoint and transaction locks and lanes wherever
the established contract requires it.

An extraction is complete when the domain package defines behavior as well
as types, its import graph and public usage compile, existing acceptance
tests exercise the new code and affected cross-package flows pass ordinary
and race tests. The maintainer waived separate review for behavior-preserving
changes in this refactor. Verify ownership, admission and callback contracts
with the affected suites. Keep no new shared utility package solely to break
an import cycle.
