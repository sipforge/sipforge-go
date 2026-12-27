# Design

Move candidate traversal, UDP promotion, stateful failover and owned send context operations into `signaling`. Move standalone Via construction and response candidate selection. Preserve inline and pending results, first failure and alternate order, one-shot body handling and lane handoff. Endpoint retains resource admission and SIP I/O.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
