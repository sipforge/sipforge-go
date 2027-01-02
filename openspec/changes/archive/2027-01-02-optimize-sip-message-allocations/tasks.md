# Tasks

## 1. Preparation and owned storage

- [x] 1.1 Remove unnecessary temporary response header collections and preserve ordered copying, validation, stable tags and dependent dialog/CANCEL behavior.
- [x] 1.2 Reduce ordered-row growth and independent header-copy allocations without changing parser behavior, public API or ownership.
- [x] 1.3 Independently test exact wire order and grouping, compact names, 100 Trying versus other status, malformed fields, typed and generic clone independence, nil/empty storage and growth past the initial capacity.

## 2. Measurement and verification

- [x] 2.1 Compare the unchanged request, response and envelope component benchmarks and representative matched SIP exchange profiles. Preserve identities, counts, CPU, allocations and limitations.
- [x] 2.2 Pass formatting, build, vet, ordinary and race suites and lint, plus independent code and protocol reviews. Resolve findings.
- [x] 2.3 Update traceability, evidence and roadmap, validate OpenSpec strictly and archive after verification.
