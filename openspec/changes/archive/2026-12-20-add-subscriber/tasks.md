## 1. Native transaction and dialog integration

- [x] 1.1 Admit initial and in-dialog SUBSCRIBE and preserve native transaction ordering, request ownership and authenticated continuation (handoff 11–14).
- [x] 1.2 Establish branches from accepted NOTIFY, preserve legacy routes, support GRUU and target refreshes, and process subscription CANCEL without changing its original transaction (17, 28, 45–46).

## 2. NOTIFY and subscriber lifecycle

- [x] 2.1 Enforce exact identity, package dispatch and opt-in ID adoption, including default responses and callback-selected native finals (15–20).
- [x] 2.2 Keep lease, renewal interval and confirmation deadlines independent per branch. Implement refresh errors, fetch, unsubscribe and rejected-NOTIFY recovery (21–27, 45–46).

## 3. Verification and traceability

- [x] 3.1 Run independent wire and timer regressions, exact baseline and supported Go checks, and offline Linux and Windows verification.
- [x] 3.2 Complete independent code and protocol reviews, resolve findings, and update progress and coverage with observed results.
