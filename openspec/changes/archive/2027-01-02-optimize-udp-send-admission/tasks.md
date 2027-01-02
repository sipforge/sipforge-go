# Tasks

## 1. Bounded socket writes

- [x] 1.1 Implement bounded, cancellation-aware prepared UDP write waiting, with exclusive deadline ownership and unchanged generic lanes.
- [x] 1.2 Independently verify concurrent prepared sends, operation and byte limits, pre-commit cancellation, pause, close and deadline isolation with controlled barriers.
- [x] 1.3 Verify public endpoint concurrent structured and raw UDP sends and existing transaction lifecycle and logging tests.

## 2. Measurement and verification

- [x] 2.1 Repeat the baseline occupied-direction concurrency probe and matched endpoint workloads. Record counted outcomes, CPU and allocation cost, build identities and limitations.
- [x] 2.2 Run formatting, root build, vet, ordinary and race suites and configured lint. Obtain independent code and protocol reviews and resolve findings.
- [x] 2.3 Update traceability, evidence and roadmap, validate OpenSpec strictly and archive after verification.
