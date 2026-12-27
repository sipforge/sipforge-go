## Decisions

`routing.ResolvePlatform` returns the ordered, bounded location candidates
from a literal or platform lookup. The endpoint can supply its existing
shielded lookup while standalone callers use the platform default.

`routing.ResolveDNS` accepts a caller-owned resolver and context. It selects
one SRV owner, applies the accepted fallback and address-family rules, and
returns admission errors before invoking the completion. A canceled operation
suppresses further work and the caller observes its context independently.
A numeric target returns inline without using the resolver. External
resolver implementations must follow the DNS callback contract and use the
DNS resolver capacity error for refused work.

The endpoint keeps provider selection, resource accounting, completion
arbitration, logging and its shielded cancellation and trace contexts. The
existing cancellation watcher continues to deliver endpoint terminal
results. DNS fallback diagnostics remain at the endpoint after the owned
resolution work advances. No new goroutines or logging imports belong to
routing.

## Verification

Run the standalone policy checks and existing configured DNS integration,
cache, retry, trace and loopback wire tests. Repeat the blocked-writer
server response and synchronous CANCEL regressions. Use ordinary and race
tests and strict OpenSpec validation.
