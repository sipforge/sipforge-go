# Design

Finalize endpoint composition layout. Place configuration defaults and limit checks together, isolate endpoint errors, and remove redundant endpoint filename prefixes from configuration, modules, dispatch, timers, request and response methods and matching tests. Preserve public handles, initialization order, cleanup and callbacks.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
