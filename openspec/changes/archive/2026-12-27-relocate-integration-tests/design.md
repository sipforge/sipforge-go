# Design

Move dispatch experiments, the public transaction index benchmark and selected public logging acceptance tests into `integration` packages. Keep tests that assert private endpoint state alongside the endpoint owner. Preserve assertions, local-only traffic and benchmark workloads. Repoint coverage evidence to moved tests.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
