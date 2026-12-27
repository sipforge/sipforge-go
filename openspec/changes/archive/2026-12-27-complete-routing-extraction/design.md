# Design

Move asynchronous location admission, ownership, cancellation and diagnostics into `routing.Locator`. Preserve the same owner mutex and condition for joint shutdown admission. Move prepared strict route state and restoration into routing. Endpoint supplies live transport checks, send ownership, registration and forwarding guards, and stable operation errors.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
