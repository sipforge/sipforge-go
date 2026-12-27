# ADR 0005 — Endpoint service boundaries

**Status** Accepted by the maintainer. See the [migration sequence](../roadmap.md#endpoint-service-refactoring).

[ADR 0004](0004-domain-packages.md) introduced domain packages. Before these changes, the root owned the live integration through shared private endpoint fields, including direct references between transaction and dialog records. It held 66 implementation files and 93 test files.

## Decision

Keep `sipforge.NewEndpoint` and `sipforge.Config` as the entry point. Move composition into `endpoint` and use root aliases or small forwarding constructors where they preserve useful entry points. Put live transports and their registry in `transport`, transaction engines in `transaction`, and dialog branches and their integrations in `dialog`. The `signaling` package coordinates stateful and stateless delivery. The `forwarding` package owns forwarding projection and upstream association policy. The `routing` package owns route preparation and resolver selection. Reuse existing packages when they already own the work.

Endpoint composition supplies concrete services and narrowly scoped operations. Transport owns I/O and metadata and depends on SIP data and private runtime services. Transactions consume transport and routing services. Dialogs consume transaction results. Signaling and forwarding compose the services they need. Endpoint supplies the application hooks and combines the domain services. Domain services must neither import the root or endpoint nor require a general interface exposing the endpoint's state.

Begin with private packages for reference tracking and cleanup, scheduling, network address handling and retained frames. Keep logs at the existing ownership boundaries and use the internal logger. Maintain the dependency isolation in [ADR 0003](0003-structured-logging.md).

Keep atomic admission and publication of related records at one commit point. Split lock ownership only when equivalent coordination is in place. Preserve retained and borrowed handle behavior, quotas, callback order, cancellation and shutdown. Migrate tests alongside their state owner and move public end-to-end tests into domain directories under `integration`. Change package layout and public ownership as needed for this migration.

The Go baseline, SIP wire behavior and accepted handoff requirements continue to apply. Measure root package size, verify import direction, compile public examples, and rerun ordinary and race suites and logging adapter checks. The agreed target of five to ten production files in the root guides placement. File counts are an outcome of cohesive ownership.

## Result

The root contains five production files and one file of executable
examples. Endpoint construction is available from the root and from
`endpoint`. Compatibility aliases use the defining domain types.

The `endpoint` package composes the services and owns module dispatch,
application callbacks, and shared admission. The domain packages own their
runtime state and protocol decisions. Integration tests for public logging
and dispatch workloads and the transaction benchmark live under
`integration`. White-box tests remain with the implementation they exercise.
