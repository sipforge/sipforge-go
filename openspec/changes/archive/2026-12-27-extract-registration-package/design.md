## Decisions

The public package owns the concrete client, registration-specific state,
commands, observations and validation policy. It imports the existing
endpoint package until the planned transport and transaction migrations.
The root does not import registration.

The temporary endpoint port exposes the existing preparation and admission
services, endpoint-owned reusable timer, and scoped transport operations.
The port can bind the original registrar and an opaque registration record
to a prepared send. This retains protections against generic submission and
request-target mutation. The record follows the existing shared send
lifetime. No external registry or new goroutine is needed.

Keep transport identity and socket binding snapshots under the endpoint
lock. Keep client state decisions under its own mutex and release the
same references outside that mutex as before. The port uses the existing
scheduler and guarded transaction submission. Diagnostics continue through
their current owners under ADR 0003.

## Verification

Run the migrated registration and NAT wire cases, including authorization,
interval correction, grant matching, timer and callback ordering, forced
destruction, UDP binding changes, TLS and diagnostic lifetime assertions.
Validate the new public API and the acyclic import graph. The maintainer
waived separate review for this refactor.
