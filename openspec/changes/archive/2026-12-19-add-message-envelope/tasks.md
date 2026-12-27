# Tasks

## 1. Private envelope primitives

- [x] 1.1 Implement and verify the start-line token, SIP/2.0 version, status and reason grammar, URI target selection and inline SIP target storage (envelope 1–8, 15–16).
- [x] 1.2 Implement and verify generic field scanning, folded values, exact spans, standalone consumed extent and private ownership behavior (envelope 9, 13, 17, 20 and header fields 39, 41–42). Public lookup, removal and construction remain in 2.1.

## 2. Standalone message API

- [x] 2.1 Finalize the public API details and verify default/scratch parse paths, construction, error categories, parsed frame ownership, ordered edits and clone independence (envelope 2–5, 9–17, 20, 24 and header fields 39–42).
- [x] 2.2 Verify parsed, built-in and application body lifecycle, media and binary preservation and deep copies (envelope 21–26).
- [x] 2.3 Verify bounded envelope serialization, counted output, explicit and generated metadata, size overflow, unknown sizes and a single bounded writer invocation (envelope 1, 35–38).

## 3. Integrated acceptance

- [x] 3.1 Measure the borrowed OPTIONS fast path with warmed scratch, the convenience path and repeatable encode benchmarks. Run applicable bounded fuzz checks and the repository verification matrix, then record actual results.
- [x] 3.2 Complete independent code and protocol reviews, resolve findings and run strict OpenSpec validation.

## Workflow follow-up

- Sync and archive this change once all tracked work and review gates pass, then verify the accepted specs.
