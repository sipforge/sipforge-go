# Design

Move the endpoint composition and its current private integration into `endpoint`. Move white-box tests with their current owner. Keep public root entry points as type aliases, constants, error values and forwarding constructors. Canonical reflection names follow the defining `endpoint` package. Domain extractions remain separate stages in the roadmap.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
