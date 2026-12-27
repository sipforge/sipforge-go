## 1. Publication admission and outcomes

- [x] 1.1 Admit immediate or bounded FIFO work with the Go transfer rule, preserve submitted values and apply the condition at dispatch (handoff 9, 13, 20–24).
- [x] 1.2 Preserve final response, reason and token, distinguish local failure and native timeout, and suppress discarded work on close (25–28, 33).

## 2. Renewal and authentication

- [x] 2.1 Schedule automatic refresh through endpoint timers and report optional renewal intervals. Stop pending renewal during preparation and close (28–32).
- [x] 2.2 Continue applicable Digest challenges on fresh native transactions with stable request content and session delegation (34–36).

## 3. Verification

- [x] 3.1 Run independent wire and lifecycle tests, supported Go and isolated platform checks, and resolve independent code and protocol findings.
- [x] 3.2 Verify traceability and synchronize the completed OpenSpec change.
