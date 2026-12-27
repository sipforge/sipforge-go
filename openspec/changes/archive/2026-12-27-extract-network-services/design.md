# Design

Move address handling, family values and host lookup into `internal/network`. Transport continues to expose address family values. Preserve cancellation and diagnostics through the shared owned error representation. Retain the network-addresses acceptance behavior, including counted output, scoped IPv6 and caller-owned results.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
