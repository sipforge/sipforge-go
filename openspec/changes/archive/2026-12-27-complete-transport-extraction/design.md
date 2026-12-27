# Design

Move stream connection and terminal publication state, loop delivery claims, and live UDP binding ownership into `transport`. Use the shared endpoint lock for cross-service admission and generation checks. Keep owner callbacks, transport I/O holds and deadline scheduling in endpoint adapters. Preserve shutdown, callback order, inline delivery and UDP socket generations.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
