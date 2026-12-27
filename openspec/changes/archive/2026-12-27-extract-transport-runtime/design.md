# Design

Move the native transport registry and stream send queue into `transport`. Retain the endpoint lock as the serialization point for registration admission and sending. Preserve oldest eligible UDP selection, stream reuse order, one active write lane, cancellation, terminal draining and lifecycle callbacks. Endpoint adapts its concrete message and resource holds.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
