# Design

Move backing storage, shared window accounting and retained references into `internal/frame`. Preserve counted frame bytes, cursor and message borrowing, bounds, release after shutdown and duplicate-release diagnostics per ADR 0001 and sip-endpoint frame retention. Endpoint receive contexts adapt the frame reference to their read-only public view.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
