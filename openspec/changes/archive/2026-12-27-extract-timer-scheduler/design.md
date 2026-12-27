# Design

Move the deadline and worker scheduler into `internal/scheduler`. Keep its resource holds in `internal/lifetime`. Expose the distinction between an active pending occurrence and an entry that still owns execution. Preserve the deadlines, rearm behavior, callback order and cancellation rules in timer-scheduling and runtime-lifecycle.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
