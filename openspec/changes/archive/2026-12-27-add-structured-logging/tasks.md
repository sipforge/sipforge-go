## 1. Endpoint logging contract

- [x] 1.1 Implement the typed root SPI and the endpoint-local standard-library facade. Verify silence, constructor failure, filtering and controlled shutdown.
- [x] 1.2 Implement conditional emission and neutral trace extraction, validation and capture. Verify current and asynchronous trace correlation.

## 2. Adapters and dependency isolation

- [x] 2.1 Implement the standalone Zap and Zerolog modules, synchronous JSON emission and caller-owned output.
- [x] 2.2 Verify equivalent records, threshold behavior, invalid traces, concurrent and failing writers, and external root and adapter dependency graphs.

## 3. Core instrumentation

- [x] 3.1 Instrument endpoint, UDP, TCP, TLS and loop lifecycle, framing and parser rejection, routing and service location.
- [x] 3.2 Instrument stateless sends, non-INVITE and INVITE transactions, dialog lifecycle and terminal completion.
- [x] 3.3 Verify real wire boundaries, secret exclusion, endpoint isolation, absence of callback changes and disabled and filtered allocation behavior.

## 4. Verification

- [x] 4.1 Complete root and adapter ordinary and race checks, build, vet, tidy and dependency review.
- [x] 4.2 Complete independent code review and protocol boundary review, update documentation and traceability and validate OpenSpec.

## Workflow follow-up

- Synchronize and archive the complete change before applying its logging contract to the next roadmap change.
