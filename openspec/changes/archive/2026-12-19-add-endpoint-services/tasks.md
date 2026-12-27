## 1. Endpoint services and parser configuration

- [x] 1.1 Construct named endpoints with owned scheduler and socket services, stable errors and rollback.
- [x] 1.2 Implement module admission, protected traversal, removals and ordered rollback-free teardown.
- [x] 1.3 Implement endpoint capability snapshots, atomic admission and ordered exit callbacks.
- [x] 1.4 Implement frozen custom header parser registration and all three parser entry points.

## 2. Verification

- [x] 2.1 Verify the mapped endpoint, runtime and header behavior with isolation, error, close and race regressions.
- [x] 2.2 Verify the compatibility matrix, required benchmarks, independent reviews and strict OpenSpec validation.
