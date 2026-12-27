# Design

Move request planning, Via branch derivation, response projection and wire correlation into `forwarding`. Preserve Max-Forwards, SIPS constraints, grouping and branch derivation byte for byte. Endpoint retains the local secret, validates the upstream registration and binds both legs under its existing admission and event lane.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
